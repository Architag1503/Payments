package intelligence

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type (
	ReconRunDTO       = walletdb.AnalyticsReconciliationRun
	ReconExceptionDTO = walletdb.AnalyticsReconciliationException
)

// RunReconciliation checks analytics read models against authoritative PostgreSQL payments,
// refunds, payouts, and pre-aggregated rollup tables, recording any mismatches into
// analytics_reconciliation_exceptions without silently altering authoritative ledger tables.
func (s *Service) RunReconciliation(ctx context.Context, actor Actor, tenantIDRaw string) (ReconRunDTO, error) {
	var tenantPtr *uuid.UUID
	if strings.TrimSpace(tenantIDRaw) != "" {
		tid, err := s.ResolveTenantAndAuthorize(ctx, actor, tenantIDRaw, PermAnalyticsReconcile)
		if err != nil {
			return ReconRunDTO{}, err
		}
		tenantPtr = &tid
	} else if !actor.IsPlatformAdmin && !actor.IsOpsReviewer {
		return ReconRunDTO{}, ErrPermissionDenied
	}

	wq := walletdb.New(s.store.Pool())
	rq := s.store.Reports()

	run, err := wq.CreateAnalyticsReconRun(ctx, walletdb.CreateAnalyticsReconRunParams{
		TenantID:    tenantPtr,
		TriggeredBy: actor.UserID.String(),
	})
	if err != nil {
		return ReconRunDTO{}, err
	}

	var checkedPayments, checkedRefunds, checkedAdj, checkedDays, excCount int32

	// 1. Check authoritative SUCCEEDED payments against analytics_transaction_facts.
	payRows, err := rq.Query(ctx, `
		SELECT p.id, p.merchant_id, p.amount, p.currency,
		       f.amount_minor, f.currency, f.status
		FROM payments p
		LEFT JOIN analytics_transaction_facts f
		       ON f.fact_key = ('payment:' || p.id::text || ':merchant')
		WHERE p.status = 'SUCCEEDED'
		  AND ($1::uuid IS NULL OR p.merchant_id = $1)`, tenantPtr)
	if err != nil {
		return s.failReconRun(ctx, wq, run.ID, err)
	}
	for payRows.Next() {
		var pID, merchID uuid.UUID
		var pAmt int64
		var pCur string
		var fAmt *int64
		var fCur, fStatus *string
		if err := payRows.Scan(&pID, &merchID, &pAmt, &pCur, &fAmt, &fCur, &fStatus); err != nil {
			payRows.Close()
			return s.failReconRun(ctx, wq, run.ID, err)
		}
		checkedPayments++
		switch {
		case fAmt == nil:
			excCount++
			_ = s.recordReconException(ctx, wq, run.ID, &merchID, "payment", &pID, pCur,
				"missing_fact", "high", fmt.Sprintf("%d %s (completed)", pAmt, pCur), "missing")
		case *fCur != pCur:
			excCount++
			_ = s.recordReconException(ctx, wq, run.ID, &merchID, "payment", &pID, pCur,
				"currency_mismatch", "critical", pCur, *fCur)
		case *fAmt != pAmt:
			excCount++
			_ = s.recordReconException(ctx, wq, run.ID, &merchID, "payment", &pID, pCur,
				"amount_mismatch", "critical", fmt.Sprintf("%d", pAmt), fmt.Sprintf("%d", *fAmt))
		case fStatus == nil || *fStatus != "completed":
			excCount++
			actual := ""
			if fStatus != nil {
				actual = *fStatus
			}
			_ = s.recordReconException(ctx, wq, run.ID, &merchID, "payment", &pID, pCur,
				"status_mismatch", "high", "completed", actual)
		}
	}
	payRows.Close()

	// 2. Check authoritative SUCCEEDED refunds against analytics_transaction_facts.
	refRows, err := rq.Query(ctx, `
		SELECT pr.id, pr.merchant_id, pr.amount, pr.currency, f.amount_minor, f.currency
		FROM payment_refunds pr
		LEFT JOIN analytics_transaction_facts f
		       ON f.fact_key = ('refund:' || pr.id::text || ':merchant')
		WHERE pr.status = 'SUCCEEDED'
		  AND ($1::uuid IS NULL OR pr.merchant_id = $1)`, tenantPtr)
	if err != nil {
		return s.failReconRun(ctx, wq, run.ID, err)
	}
	for refRows.Next() {
		var rID, merchID uuid.UUID
		var rAmt int64
		var rCur string
		var fAmt *int64
		var fCur *string
		if err := refRows.Scan(&rID, &merchID, &rAmt, &rCur, &fAmt, &fCur); err != nil {
			refRows.Close()
			return s.failReconRun(ctx, wq, run.ID, err)
		}
		checkedRefunds++
		if fAmt == nil {
			excCount++
			_ = s.recordReconException(ctx, wq, run.ID, &merchID, "payment_refund", &rID, rCur,
				"missing_fact", "high", fmt.Sprintf("%d %s", rAmt, rCur), "missing")
		} else if *fAmt != rAmt {
			excCount++
			_ = s.recordReconException(ctx, wq, run.ID, &merchID, "payment_refund", &rID, rCur,
				"amount_mismatch", "critical", fmt.Sprintf("%d", rAmt), fmt.Sprintf("%d", *fAmt))
		}
	}
	refRows.Close()

	// 3. Check payout_instructions: failed payouts must never appear as completed in analytics.
	poRows, err := rq.Query(ctx, `
		SELECT po.id, po.merchant_id, po.amount, po.currency, po.status, f.status
		FROM payout_instructions po
		JOIN analytics_transaction_facts f ON f.fact_key = ('payout:' || po.id::text || ':merchant')
		WHERE ($1::uuid IS NULL OR po.merchant_id = $1)`, tenantPtr)
	if err != nil {
		return s.failReconRun(ctx, wq, run.ID, err)
	}
	for poRows.Next() {
		var poID, merchID uuid.UUID
		var amt int64
		var cur, poSt, fSt string
		if err := poRows.Scan(&poID, &merchID, &amt, &cur, &poSt, &fSt); err != nil {
			poRows.Close()
			return s.failReconRun(ctx, wq, run.ID, err)
		}
		checkedAdj++
		if (poSt == "FAILED" || poSt == "REVERSED") && fSt == "completed" {
			excCount++
			_ = s.recordReconException(ctx, wq, run.ID, &merchID, "payout", &poID, cur,
				"status_mismatch", "critical", poSt, fSt)
		}
	}
	poRows.Close()

	// 4. Verify analytics_daily_metrics rollups against analytics_transaction_facts completed sums per tenant/currency.
	driftRows, err := rq.Query(ctx, `
		WITH fact_sums AS (
			SELECT tenant_id, actor_role, currency,
			       coalesce(sum(CASE WHEN status = 'completed' AND (
			           metric_bucket IN ('incoming_funds', 'dispute_recovery')
			           OR (metric_bucket = 'completed_payment' AND direction = 'inflow')
			           OR (metric_bucket = 'refund' AND direction = 'inflow')
			           OR (metric_bucket = 'wallet_transfer_in' AND is_self_transfer = false)
			       ) THEN amount_minor ELSE 0 END), 0)::bigint AS in_sum,
			       coalesce(sum(CASE WHEN status = 'completed' AND (
			           (metric_bucket = 'outgoing_funds' AND is_self_transfer = false)
			           OR (metric_bucket = 'completed_payment' AND direction = 'outflow' AND is_self_transfer = false)
			           OR (metric_bucket = 'refund' AND direction = 'outflow')
			           OR (metric_bucket = 'fee')
			           OR (metric_bucket = 'wallet_transfer_out' AND is_self_transfer = false)
			           OR metric_bucket IN ('payout', 'dispute_debit')
			       ) THEN amount_minor ELSE 0 END), 0)::bigint AS out_sum
			FROM analytics_transaction_facts
			WHERE ($1::uuid IS NULL OR tenant_id = $1)
			GROUP BY tenant_id, actor_role, currency
		),
		daily_sums AS (
			SELECT tenant_id, actor_role, currency,
			       coalesce(sum(incoming_funds_minor), 0)::bigint AS in_sum,
			       coalesce(sum(outgoing_funds_minor), 0)::bigint AS out_sum
			FROM analytics_daily_metrics
			WHERE ($1::uuid IS NULL OR tenant_id = $1)
			GROUP BY tenant_id, actor_role, currency
		)
		SELECT f.tenant_id, f.currency, f.in_sum, coalesce(d.in_sum, 0), f.out_sum, coalesce(d.out_sum, 0)
		FROM fact_sums f
		LEFT JOIN daily_sums d ON d.tenant_id = f.tenant_id AND d.actor_role = f.actor_role AND d.currency = f.currency
		WHERE f.in_sum <> coalesce(d.in_sum, 0) OR f.out_sum <> coalesce(d.out_sum, 0)`, tenantPtr)
	if err != nil {
		return s.failReconRun(ctx, wq, run.ID, err)
	}
	for driftRows.Next() {
		var tid uuid.UUID
		var cur string
		var fIn, dIn, fOut, dOut int64
		if err := driftRows.Scan(&tid, &cur, &fIn, &dIn, &fOut, &dOut); err != nil {
			driftRows.Close()
			return s.failReconRun(ctx, wq, run.ID, err)
		}
		checkedDays++
		excCount++
		_ = s.recordReconException(ctx, wq, run.ID, &tid, "daily_metrics", nil, cur,
			"metric_drift", "high",
			fmt.Sprintf("in=%d out=%d", fIn, fOut),
			fmt.Sprintf("in=%d out=%d", dIn, dOut))
	}
	driftRows.Close()

	finalStatus := "MATCHED"
	if excCount > 0 {
		finalStatus = "EXCEPTIONS_FOUND"
	}
	summary, _ := json.Marshal(map[string]any{
		"checked_payments":    checkedPayments,
		"checked_refunds":     checkedRefunds,
		"checked_adjustments": checkedAdj,
		"exceptions_found":    excCount,
	})
	return wq.CompleteAnalyticsReconRun(ctx, walletdb.CompleteAnalyticsReconRunParams{
		Status:             finalStatus,
		CheckedPayments:    checkedPayments,
		CheckedRefunds:     checkedRefunds,
		CheckedAdjustments: checkedAdj,
		CheckedLedgerDays:  checkedDays,
		ExceptionsCount:    excCount,
		Summary:            summary,
		ID:                 run.ID,
	})
}

func (s *Service) failReconRun(ctx context.Context, wq *walletdb.Queries, runID uuid.UUID, cause error) (ReconRunDTO, error) {
	summary, _ := json.Marshal(map[string]any{"error": cause.Error()})
	_, _ = wq.CompleteAnalyticsReconRun(ctx, walletdb.CompleteAnalyticsReconRunParams{
		Status:  "FAILED",
		Summary: summary,
		ID:      runID,
	})
	return ReconRunDTO{}, cause
}

func (s *Service) recordReconException(
	ctx context.Context,
	wq *walletdb.Queries,
	runID uuid.UUID,
	tenantID *uuid.UUID,
	srcType string,
	srcID *uuid.UUID,
	cur, mismatchType, severity, expected, actual string,
) error {
	metricReconExceptions.WithLabelValues(mismatchType, severity).Inc()
	details, _ := json.Marshal(map[string]any{"expected": expected, "actual": actual})
	_, err := wq.InsertAnalyticsReconException(ctx, walletdb.InsertAnalyticsReconExceptionParams{
		RunID:         runID,
		TenantID:      tenantID,
		SourceType:    srcType,
		SourceID:      srcID,
		Currency:      cur,
		MismatchType:  mismatchType,
		Severity:      severity,
		ExpectedValue: expected,
		ActualValue:   actual,
		Details:       details,
	})
	return err
}

// ListReconciliationRuns lists recent reconciliation audit runs.
func (s *Service) ListReconciliationRuns(ctx context.Context, actor Actor, tenantIDRaw string, limit int32) ([]ReconRunDTO, error) {
	var tenantPtr *uuid.UUID
	if strings.TrimSpace(tenantIDRaw) != "" {
		tid, err := s.ResolveTenantAndAuthorize(ctx, actor, tenantIDRaw, PermAnalyticsReconcile)
		if err != nil {
			return nil, err
		}
		tenantPtr = &tid
	} else if !actor.IsPlatformAdmin && !actor.IsOpsReviewer {
		return nil, ErrPermissionDenied
	}
	if limit <= 0 || limit > MaxPageLimit {
		limit = DefaultPageLimit
	}
	return walletdb.New(s.store.Reports()).ListAnalyticsReconRuns(ctx, walletdb.ListAnalyticsReconRunsParams{
		TenantID: tenantPtr, PageSize: limit,
	})
}

// ListReconciliationExceptions returns open/resolved discrepancy exceptions.
func (s *Service) ListReconciliationExceptions(ctx context.Context, actor Actor, tenantIDRaw, status string, limit int32) ([]ReconExceptionDTO, error) {
	var tenantPtr *uuid.UUID
	if strings.TrimSpace(tenantIDRaw) != "" {
		tid, err := s.ResolveTenantAndAuthorize(ctx, actor, tenantIDRaw, PermAnalyticsReconcile)
		if err != nil {
			return nil, err
		}
		tenantPtr = &tid
	} else if !actor.IsPlatformAdmin && !actor.IsOpsReviewer {
		return nil, ErrPermissionDenied
	}
	if limit <= 0 || limit > MaxPageLimit {
		limit = DefaultPageLimit
	}
	return walletdb.New(s.store.Reports()).ListAnalyticsReconExceptions(ctx, walletdb.ListAnalyticsReconExceptionsParams{
		Status: strings.ToUpper(strings.TrimSpace(status)), TenantID: tenantPtr, PageSize: limit,
	})
}

// ResolveReconciliationException records audited resolution notes for an exception.
func (s *Service) ResolveReconciliationException(ctx context.Context, actor Actor, excID uuid.UUID, status, notes string) (ReconExceptionDTO, error) {
	if !actor.IsPlatformAdmin {
		return ReconExceptionDTO{}, ErrPermissionDenied
	}
	if err := ValidateNoSensitiveData(notes); err != nil {
		return ReconExceptionDTO{}, err
	}
	st := strings.ToUpper(strings.TrimSpace(status))
	if st != "ACKNOWLEDGED" && st != "RESOLVED" && st != "IGNORED" {
		var v apperr.ValidationError
		v.Add("status", "must be ACKNOWLEDGED, RESOLVED, or IGNORED")
		return ReconExceptionDTO{}, v.Err()
	}
	row, err := walletdb.New(s.store.Pool()).ResolveAnalyticsReconException(ctx, walletdb.ResolveAnalyticsReconExceptionParams{
		Status:          st,
		ResolutionNotes: strings.TrimSpace(notes),
		ResolvedBy:      actor.UserID.String(),
		ID:              excID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return ReconExceptionDTO{}, ErrReconExcNotFound
	}
	return row, err
}
