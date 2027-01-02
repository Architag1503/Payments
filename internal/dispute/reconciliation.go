package dispute

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/platform/audit"
	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/fiston-user/payments/internal/wallet/walletevents"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func (s *Service) createReconExceptionTx(
	ctx context.Context,
	q *walletdb.Queries,
	disputeID, merchantID *uuid.UUID,
	providerCode, providerDisputeRef, mismatchType, severity string,
	expectedState, actualState any,
	idemKey string,
) (walletdb.DisputeReconciliationRecord, error) {
	expBytes, _ := json.Marshal(expectedState)
	actBytes, _ := json.Marshal(actualState)
	if len(expBytes) == 0 {
		expBytes = []byte(`{}`)
	}
	if len(actBytes) == 0 {
		actBytes = []byte(`{}`)
	}

	// Avoid duplicate open exceptions for identical (provider_code, provider_dispute_ref, mismatch_type).
	if providerDisputeRef != "" {
		existing, err := q.ListDisputeReconciliationRecords(ctx, walletdb.ListDisputeReconciliationRecordsParams{
			Status:       "OPEN",
			ProviderCode: providerCode,
			LimitRows:    100,
		})
		if err == nil {
			for _, rec := range existing {
				if rec.ProviderDisputeRef == providerDisputeRef && rec.MismatchType == mismatchType {
					return rec, nil
				}
			}
		}
	}

	rec, err := q.CreateDisputeReconciliationRecord(ctx, walletdb.CreateDisputeReconciliationRecordParams{
		DisputeID:          disputeID,
		MerchantID:         merchantID,
		ProviderCode:       cmpStr(providerCode, "internal"),
		ProviderDisputeRef: providerDisputeRef,
		MismatchType:       mismatchType,
		Severity:           cmpStr(severity, "high"),
		ExpectedState:      expBytes,
		ActualState:        actBytes,
		Status:             "OPEN",
		IdempotencyKey:     idemKey,
	})
	if err != nil {
		return rec, err
	}
	metricReconMismatchTotal.WithLabelValues(mismatchType, cmpStr(providerCode, "internal")).Inc()
	return rec, nil
}

// RunProviderReconciliation compares internal Paynest disputes, evidence submissions, and financial adjustments
// against authoritative provider statements without silently altering ledger entries.
func (s *Service) RunProviderReconciliation(ctx context.Context, actor Actor, req TriggerReconciliationInput) (ReconciliationReport, error) {
	if !actor.IsOpsReviewer && !actor.IsPlatformAdmin {
		metricSecurityEventsTotal.WithLabelValues("reconciliation_unauthorized").Inc()
		return ReconciliationReport{}, ErrPermissionDenied
	}
	pCode := strings.ToLower(strings.TrimSpace(req.ProviderCode))
	if pCode == "" {
		pCode = "sandbox"
	}
	p, ok := s.providers.Get(pCode)
	if !ok {
		return ReconciliationReport{}, provider.ErrProviderNotFound
	}
	caps, err := s.registryCapabilities(ctx, pCode)
	if err != nil {
		return ReconciliationReport{}, err
	}
	if !caps.SupportsDisputeReconciliation {
		return ReconciliationReport{}, provider.ErrDisputeReconciliationNotSupported
	}
	dp, ok := p.(provider.DisputeProvider)
	if !ok {
		return ReconciliationReport{}, provider.ErrDisputeReconciliationNotSupported
	}

	var from, to time.Time
	if req.From != nil {
		from = req.From.UTC()
	}
	if req.To != nil {
		to = req.To.UTC()
	}
	items, err := dp.ListDisputeReconciliations(ctx, from, to)
	if err != nil {
		return ReconciliationReport{}, err
	}

	report := ReconciliationReport{
		ProviderCode:      pCode,
		CheckedAt:         s.nowUTC(),
		ProviderItemsSeen: len(items),
	}

	seenRefs := make(map[string]struct{}, len(items))
	for _, it := range items {
		seenRefs[it.ProviderDisputeRef] = struct{}{}
		var createdEx *walletdb.DisputeReconciliationRecord
		err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
			d, err := q.LockDisputeByProviderRef(ctx, walletdb.LockDisputeByProviderRefParams{
				ProviderCode:       pCode,
				ProviderDisputeRef: it.ProviderDisputeRef,
			})
			if errors.Is(err, pgx.ErrNoRows) {
				ex, cErr := s.createReconExceptionTx(ctx, q, nil, nil, pCode, it.ProviderDisputeRef, "missing_internal_dispute", "critical", map[string]any{"internal": "none"}, it, "miss-int:"+pCode+":"+it.ProviderDisputeRef)
				if cErr != nil {
					return cErr
				}
				createdEx = &ex
				return nil
			}
			if err != nil {
				return err
			}

			expectedStatus := mapProviderStatusToInternal(it.Status, Category(d.DisputeCategory))
			if expectedStatus != Status(d.Status) && Status(d.Status) != StatusClosed {
				ex, cErr := s.createReconExceptionTx(ctx, q, &d.ID, &d.MerchantID, pCode, d.ProviderDisputeRef, "status_mismatch", "high", map[string]any{"provider_status": it.Status, "expected_internal": expectedStatus}, map[string]any{"actual_internal": d.Status}, "stat:"+pCode+":"+d.ProviderDisputeRef)
				if cErr != nil {
					return cErr
				}
				createdEx = &ex
				_, _ = tx.Exec(ctx, `UPDATE disputes SET status = 'REQUIRES_RECONCILIATION', version = version + 1, updated_at = now() WHERE id = $1`, d.ID)
				_ = enqueueDisputeOutboxTx(ctx, q, walletevents.DisputeReconciliationRequired, d, nil, "provider reconciliation status mismatch", "", d.Status)
			}

			if it.FeeAmount > 0 && it.FeeAmount != d.FeeAmount {
				ex, cErr := s.createReconExceptionTx(ctx, q, &d.ID, &d.MerchantID, pCode, d.ProviderDisputeRef, "fee_mismatch", "medium", map[string]any{"provider_fee": it.FeeAmount}, map[string]any{"internal_fee": d.FeeAmount}, "fee:"+pCode+":"+d.ProviderDisputeRef)
				if cErr == nil {
					createdEx = &ex
				}
			}
			if it.Status == provider.DisputeStatusWon && it.ReturnedAmount > 0 && d.FinancialStatus != string(FinReturned) {
				ex, cErr := s.createReconExceptionTx(ctx, q, &d.ID, &d.MerchantID, pCode, d.ProviderDisputeRef, "settlement_mismatch", "high", map[string]any{"returned_amount": it.ReturnedAmount}, map[string]any{"financial_status": d.FinancialStatus}, "ret:"+pCode+":"+d.ProviderDisputeRef)
				if cErr == nil {
					createdEx = &ex
				}
			}
			if it.SubmissionRef != "" {
				subs, _ := q.ListDisputeSubmissionsByDispute(ctx, d.ID)
				for _, sub := range subs {
					if sub.Status != "SUBMITTED" {
						_, _ = tx.Exec(ctx, `UPDATE dispute_submissions SET status = 'SUBMITTED', provider_submission_ref = $2, updated_at = now() WHERE id = $1`, sub.ID, it.SubmissionRef)
						report.SubmissionLookups++
					}
				}
			}
			return nil
		})
		if err != nil {
			return report, err
		}
		if createdEx != nil {
			report.ExceptionsCreated++
			report.Records = append(report.Records, mapReconRecordView(*createdEx))
		}
	}

	// Check for open internal provider disputes missing from recent provider statement if unbounded check fails.
	_ = s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		rows, err := tx.Query(ctx, `
			SELECT id, merchant_id, provider_dispute_ref, status
			FROM disputes
			WHERE provider_code = $1
			  AND provider_dispute_ref <> ''
			  AND status NOT IN ('CLOSED', 'WON', 'LOST', 'WITHDRAWN', 'EXPIRED')
		`, pCode)
		if err != nil {
			return err
		}
		defer rows.Close()
		type missingCandidate struct {
			id, merchant uuid.UUID
			ref, st      string
		}
		var missing []missingCandidate
		for rows.Next() {
			var mc missingCandidate
			if err := rows.Scan(&mc.id, &mc.merchant, &mc.ref, &mc.st); err == nil {
				if _, ok := seenRefs[mc.ref]; !ok && len(items) > 0 {
					missing = append(missing, mc)
				}
			}
		}
		rows.Close()
		for _, mc := range missing {
			ex, cErr := s.createReconExceptionTx(ctx, q, &mc.id, &mc.merchant, pCode, mc.ref, "missing_provider_event", "medium", map[string]any{"internal_status": mc.st}, map[string]any{"provider_statement": "not_listed"}, "miss-prov:"+pCode+":"+mc.ref)
			if cErr == nil {
				report.ExceptionsCreated++
				report.Records = append(report.Records, mapReconRecordView(ex))
			}
		}
		return nil
	})
	return report, nil
}

// ListReconciliationRecords lists open or historical dispute reconciliation discrepancies.
func (s *Service) ListReconciliationRecords(ctx context.Context, actor Actor, merchantID *uuid.UUID, status, providerCode string, limit int32) ([]ReconciliationRecordView, error) {
	if !actor.IsOpsReviewer && !actor.IsPlatformAdmin && merchantID == nil {
		return nil, ErrPermissionDenied
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var mID uuid.UUID
	if merchantID != nil {
		mID = *merchantID
	}
	var out []ReconciliationRecordView
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		if mID != uuid.Nil {
			if _, err := authorizeMerchantScopeTx(ctx, q, actor, mID, nil, scopeRead); err != nil {
				return err
			}
		}
		rows, err := q.ListDisputeReconciliationRecords(ctx, walletdb.ListDisputeReconciliationRecordsParams{
			Status:       strings.ToUpper(strings.TrimSpace(status)),
			ProviderCode: strings.ToLower(strings.TrimSpace(providerCode)),
			MerchantID:   mID,
			LimitRows:    limit,
		})
		if err != nil {
			return err
		}
		for _, r := range rows {
			out = append(out, mapReconRecordView(r))
		}
		return nil
	})
	return out, err
}

// ResolveReconciliationRecord acknowledges or resolves a discrepancy with mandatory operator notes & audit trail.
func (s *Service) ResolveReconciliationRecord(ctx context.Context, actor Actor, recordID uuid.UUID, req ResolveReconInput) (ReconciliationRecordView, error) {
	if !actor.IsOpsReviewer && !actor.IsPlatformAdmin {
		return ReconciliationRecordView{}, ErrPermissionDenied
	}
	st := strings.ToUpper(strings.TrimSpace(req.Status))
	if st != "ACKNOWLEDGED" && st != "RESOLVED" && st != "IGNORED" {
		return ReconciliationRecordView{}, fmt.Errorf("%w: status must be ACKNOWLEDGED, RESOLVED, or IGNORED", ErrInvalidTransition)
	}
	var upd walletdb.DisputeReconciliationRecord
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		var err error
		upd, err = q.ResolveDisputeReconciliationRecord(ctx, walletdb.ResolveDisputeReconciliationRecordParams{
			Status:          st,
			ResolutionNotes: strings.TrimSpace(req.ResolutionNotes),
			ResolvedBy:      actor.UserID.String(),
			ID:              recordID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrReconciliationNotFound
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{
			Actor:   actor.UserID.String(),
			Action:  "dispute.reconciliation.resolve",
			Target:  upd.ID.String(),
			Details: map[string]any{"status": st, "notes": req.ResolutionNotes, "mismatch_type": upd.MismatchType},
		})
	})
	if err != nil {
		return ReconciliationRecordView{}, err
	}
	return mapReconRecordView(upd), nil
}

// ListStuckSubmissions returns dispute evidence submissions currently awaiting recovery or manual attention.
func (s *Service) ListStuckSubmissions(ctx context.Context, actor Actor, limit int32) ([]SubmissionView, error) {
	if !actor.IsOpsReviewer && !actor.IsPlatformAdmin {
		return nil, ErrPermissionDenied
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var out []SubmissionView
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		rows, err := q.ListStuckDisputeSubmissions(ctx, limit)
		if err != nil {
			return err
		}
		for _, r := range rows {
			out = append(out, mapSubmissionView(r))
		}
		return nil
	})
	return out, err
}

// GetOperationalSummary computes live operational dispute metrics scoped by merchant (or platform-wide for ops).
func (s *Service) GetOperationalSummary(ctx context.Context, actor Actor, merchantID *uuid.UUID) (OperationalSummary, error) {
	sum := OperationalSummary{
		ByCategory:      make(map[string]int64),
		ByReason:        make(map[string]int64),
		ByCurrencyMinor: make(map[string]int64),
	}
	var mID *uuid.UUID
	if merchantID != nil && *merchantID != uuid.Nil {
		mID = merchantID
	} else if !actor.IsOpsReviewer && !actor.IsPlatformAdmin {
		id := actor.UserID
		mID = &id
	}

	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		if mID != nil {
			if _, err := authorizeMerchantScopeTx(ctx, q, actor, *mID, nil, scopeRead); err != nil {
				return err
			}
		} else if !actor.IsOpsReviewer && !actor.IsPlatformAdmin {
			return ErrPermissionDenied
		}
		where := ""
		var args []any
		if mID != nil {
			where = "WHERE merchant_id = $1"
			args = append(args, *mID)
		}
		_ = tx.QueryRow(ctx, fmt.Sprintf(`
			SELECT
				count(*) FILTER (WHERE status = 'OPEN')::bigint,
				count(*) FILTER (WHERE status IN ('UNDER_REVIEW', 'NEEDS_INFORMATION'))::bigint,
				count(*) FILTER (WHERE status IN ('EVIDENCE_REQUIRED', 'EVIDENCE_IN_PROGRESS', 'READY_FOR_SUBMISSION'))::bigint,
				count(*) FILTER (WHERE status IN ('SUBMISSION_PENDING', 'SUBMITTED', 'PROVIDER_REVIEW'))::bigint,
				count(*) FILTER (WHERE status IN ('WON', 'PARTIALLY_WON'))::bigint,
				count(*) FILTER (WHERE status = 'LOST')::bigint,
				count(*) FILTER (WHERE status = 'REQUIRES_RECONCILIATION')::bigint
			FROM disputes %s
		`, where), args...).Scan(
			&sum.OpenCount, &sum.UnderReviewCount, &sum.EvidenceRequired,
			&sum.SubmittedCount, &sum.WonCount, &sum.LostCount, &sum.RequiresReconCount,
		)

		now := s.nowUTC()
		dlWhere := ""
		dlArgs := []any{now, now.Add(24 * time.Hour)}
		if mID != nil {
			dlWhere = "AND merchant_id = $3"
			dlArgs = append(dlArgs, *mID)
		}
		_ = tx.QueryRow(ctx, fmt.Sprintf(`
			SELECT
				count(*) FILTER (WHERE due_at <= $1 AND status IN ('ACTIVE', 'WARNING_SENT', 'ESCALATED'))::bigint,
				count(*) FILTER (WHERE due_at > $1 AND due_at <= $2 AND status IN ('ACTIVE', 'WARNING_SENT'))::bigint
			FROM dispute_deadlines WHERE 1=1 %s
		`, dlWhere), dlArgs...).Scan(&sum.OverdueDeadlines, &sum.UpcomingDeadlines24h)

		_ = tx.QueryRow(ctx, fmt.Sprintf(`SELECT count(*)::bigint FROM dispute_submissions %s`, func() string {
			if mID != nil {
				return "WHERE status IN ('QUEUED', 'FAILED', 'UNKNOWN', 'REQUIRES_RECONCILIATION') AND merchant_id = $1"
			}
			return "WHERE status IN ('QUEUED', 'FAILED', 'UNKNOWN', 'REQUIRES_RECONCILIATION')"
		}()), args...).Scan(&sum.StuckSubmissions)

		rows, _ := tx.Query(ctx, fmt.Sprintf(`SELECT dispute_category, count(*)::bigint FROM disputes %s GROUP BY dispute_category`, where), args...)
		for rows.Next() {
			var k string
			var c int64
			if rows.Scan(&k, &c) == nil {
				sum.ByCategory[k] = c
			}
		}
		rows.Close()

		rows2, _ := tx.Query(ctx, fmt.Sprintf(`SELECT normalized_reason, count(*)::bigint FROM disputes %s GROUP BY normalized_reason`, where), args...)
		for rows2.Next() {
			var k string
			var c int64
			if rows2.Scan(&k, &c) == nil {
				sum.ByReason[k] = c
			}
		}
		rows2.Close()

		rows3, _ := tx.Query(ctx, fmt.Sprintf(`SELECT currency, coalesce(sum(amount), 0)::bigint FROM disputes %s GROUP BY currency`, where), args...)
		for rows3.Next() {
			var k string
			var a int64
			if rows3.Scan(&k, &a) == nil {
				sum.ByCurrencyMinor[k] = a
			}
		}
		rows3.Close()
		return nil
	})
	return sum, err
}

func mapReconRecordView(r walletdb.DisputeReconciliationRecord) ReconciliationRecordView {
	return ReconciliationRecordView{
		ID:                 r.ID,
		DisputeID:          r.DisputeID,
		MerchantID:         r.MerchantID,
		ProviderCode:       r.ProviderCode,
		ProviderDisputeRef: r.ProviderDisputeRef,
		MismatchType:       r.MismatchType,
		Severity:           r.Severity,
		ExpectedState:      r.ExpectedState,
		ActualState:        r.ActualState,
		Status:             r.Status,
		ResolutionNotes:    r.ResolutionNotes,
		ResolvedBy:         r.ResolvedBy,
		ResolvedAt: func() *time.Time {
			if r.ResolvedAt.Valid {
				t := r.ResolvedAt.Time
				return &t
			}
			return nil
		}(),
		CreatedAt: r.CreatedAt,
	}
}
