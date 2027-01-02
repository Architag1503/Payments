package subscription

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// RecurringCurrencyMetric aggregates recurring revenue volume per currency safely
// without mixing currencies or using float arithmetic.
type RecurringCurrencyMetric struct {
	Currency               string `json:"currency"`
	MonthlyEquivalentMinor int64  `json:"monthly_equivalent_minor"`
	FormattedMRR           string `json:"formatted_mrr"`
	ActiveSubscriptions    int64  `json:"active_subscriptions"`
}

// BillingSummary bundles merchant subscription lifecycle counts, MRR equivalents, and cycle outcomes.
type BillingSummary struct {
	MerchantID      uuid.UUID                                 `json:"merchant_id,omitempty"`
	Subscriptions   walletdb.GetMerchantSubscriptionCountsRow `json:"subscriptions"`
	Cycles          walletdb.GetBillingSummaryMetricsRow      `json:"cycles"`
	RecurringByCurr []RecurringCurrencyMetric                 `json:"recurring_by_currency"`
}

// GetBillingCycle retrieves a cycle enforcing merchant/customer/ops authorization.
func (s *Service) GetBillingCycle(ctx context.Context, callerID uuid.UUID, isOps bool, cycleID uuid.UUID) (BillingCycle, error) {
	row, err := s.q().GetBillingCycleByID(ctx, cycleID)
	if errors.Is(err, pgx.ErrNoRows) {
		return BillingCycle{}, ErrCycleNotFound
	}
	if err != nil {
		return BillingCycle{}, err
	}
	if !isOps && row.MerchantID != callerID && row.CustomerID != callerID {
		return BillingCycle{}, ErrCycleNotFound
	}
	return toBillingCycle(row), nil
}

// ListBillingCycles returns paginated billing cycles for merchantID (or all for ops).
func (s *Service) ListBillingCycles(ctx context.Context, callerID uuid.UUID, isOps bool, subID *uuid.UUID, status string, from, to *time.Time, cursor string, limit int) ([]BillingCycle, string, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	hasCur, cTime, cID, err := decodeCursor(cursor)
	if err != nil {
		var v apperr.ValidationError
		v.Add("cursor", "invalid cursor")
		return nil, "", v.Err()
	}
	var merchID, sID uuid.UUID
	var hasMerch, hasSub bool
	if !isOps {
		hasMerch = true
		merchID = callerID
	}
	if subID != nil && *subID != uuid.Nil {
		hasSub = true
		sID = *subID
	}
	var fromT, toT time.Time
	var hasFrom, hasTo bool
	if from != nil {
		hasFrom = true
		fromT = from.UTC()
	}
	if to != nil {
		hasTo = true
		toT = to.UTC()
	}
	rows, err := s.reportsQ().ListBillingCycles(ctx, walletdb.ListBillingCyclesParams{
		HasMerchant:     hasMerch,
		MerchantID:      merchID,
		HasSubscription: hasSub,
		SubscriptionID:  sID,
		Status:          strings.ToUpper(strings.TrimSpace(status)),
		HasFrom:         hasFrom,
		FromTime:        fromT,
		HasTo:           hasTo,
		ToTime:          toT,
		HasCursor:       hasCur,
		CursorCreatedAt: cTime,
		CursorID:        cID,
		PageSize:        int32(limit + 1),
	})
	if err != nil {
		return nil, "", err
	}
	var next string
	if len(rows) > limit {
		last := rows[limit-1]
		next = encodeCursor(last.CreatedAt, last.ID)
		rows = rows[:limit]
	}
	out := make([]BillingCycle, len(rows))
	for i, r := range rows {
		out[i] = toBillingCycle(r)
	}
	return out, next, nil
}

// ListBillingAttempts queries collection attempt history isolated by merchant owner (or ops).
func (s *Service) ListBillingAttempts(ctx context.Context, callerID uuid.UUID, isOps bool, cycleID *uuid.UUID, outcome string, limit int) ([]BillingAttempt, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	var merchID, cID uuid.UUID
	var hasMerch, hasCyc bool
	if !isOps {
		hasMerch = true
		merchID = callerID
	}
	if cycleID != nil && *cycleID != uuid.Nil {
		hasCyc = true
		cID = *cycleID
	}
	rows, err := s.reportsQ().ListMerchantBillingAttempts(ctx, walletdb.ListMerchantBillingAttemptsParams{
		HasMerchant:    hasMerch,
		MerchantID:     merchID,
		HasCycle:       hasCyc,
		BillingCycleID: cID,
		Outcome:        strings.ToUpper(strings.TrimSpace(outcome)),
		PageSize:       int32(limit),
	})
	if err != nil {
		return nil, err
	}
	out := make([]BillingAttempt, len(rows))
	for i, r := range rows {
		out[i] = toBillingAttempt(r)
	}
	return out, nil
}

// GetBillingSummary computes integer-exact recurring analytics & cycle metrics per merchant.
func (s *Service) GetBillingSummary(ctx context.Context, merchantID uuid.UUID, isOps bool) (BillingSummary, error) {
	counts, err := s.reportsQ().GetMerchantSubscriptionCounts(ctx, merchantID)
	if err != nil {
		return BillingSummary{}, err
	}
	cycStats, err := s.reportsQ().GetBillingSummaryMetrics(ctx, walletdb.GetBillingSummaryMetricsParams{
		HasMerchant: true,
		MerchantID:  merchantID,
	})
	if err != nil {
		return BillingSummary{}, err
	}
	volRows, err := s.reportsQ().GetMerchantActiveRecurringVolumeByCurrency(ctx, merchantID)
	if err != nil {
		return BillingSummary{}, err
	}
	mrrMap := map[string]*RecurringCurrencyMetric{}
	var currencies []string
	for _, r := range volRows {
		m, ok := mrrMap[r.Currency]
		if !ok {
			m = &RecurringCurrencyMetric{Currency: r.Currency}
			mrrMap[r.Currency] = m
			currencies = append(currencies, r.Currency)
		}
		m.ActiveSubscriptions += r.SubscriptionCount
		m.MonthlyEquivalentMinor += normalizeToMonthlyMinor(r.TotalPlanAmountMinor, BillingInterval(r.BillingInterval), int(r.IntervalCount))
	}
	recList := make([]RecurringCurrencyMetric, 0, len(currencies))
	for _, cur := range currencies {
		m := mrrMap[cur]
		m.FormattedMRR = formatMoney(m.MonthlyEquivalentMinor, cur)
		recList = append(recList, *m)
	}
	return BillingSummary{
		MerchantID:      merchantID,
		Subscriptions:   counts,
		Cycles:          cycStats,
		RecurringByCurr: recList,
	}, nil
}

func normalizeToMonthlyMinor(amount int64, interval BillingInterval, count int) int64 {
	if count < 1 {
		count = 1
	}
	switch interval {
	case IntervalDaily:
		return (amount * 30) / int64(count)
	case IntervalWeekly:
		return (amount * 52) / (12 * int64(count))
	case IntervalMonthly:
		return amount / int64(count)
	case IntervalQuarterly:
		return amount / (3 * int64(count))
	case IntervalSemiAnnually:
		return amount / (6 * int64(count))
	case IntervalAnnually:
		return amount / (12 * int64(count))
	default:
		return amount
	}
}

// ListAdminBillingJobs lists durable jobs for operational inspection.
func (s *Service) ListAdminBillingJobs(ctx context.Context, merchantID *uuid.UUID, status string, limit int) ([]BillingJob, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var mid uuid.UUID
	var hasMerch bool
	if merchantID != nil && *merchantID != uuid.Nil {
		hasMerch = true
		mid = *merchantID
	}
	rows, err := s.reportsQ().ListBillingJobs(ctx, walletdb.ListBillingJobsParams{
		HasMerchant: hasMerch,
		MerchantID:  mid,
		Status:      strings.ToUpper(strings.TrimSpace(status)),
		PageSize:    int32(limit),
	})
	if err != nil {
		return nil, err
	}
	out := make([]BillingJob, len(rows))
	for i, r := range rows {
		out[i] = toBillingJob(r)
	}
	return out, nil
}

// GetAdminBillingJob fetches one durable job by ID.
func (s *Service) GetAdminBillingJob(ctx context.Context, jobID uuid.UUID) (BillingJob, error) {
	row, err := s.q().GetBillingJobByID(ctx, jobID)
	if errors.Is(err, pgx.ErrNoRows) {
		return BillingJob{}, ErrJobNotFound
	}
	if err != nil {
		return BillingJob{}, err
	}
	return toBillingJob(row), nil
}

// AdminBillingHealth reports durable scheduler queue depths, expired leases, and ambiguous holds.
func (s *Service) AdminBillingHealth(ctx context.Context) (map[string]any, error) {
	now := s.nowUTC()
	var queued, claimed, waitingRetry, awaitingRec, expiredLeases int64
	_ = s.store.Reports().QueryRow(ctx, `
		SELECT
			count(*) FILTER (WHERE status = 'QUEUED')::bigint,
			count(*) FILTER (WHERE status = 'CLAIMED')::bigint,
			count(*) FILTER (WHERE status = 'WAITING_RETRY')::bigint,
			count(*) FILTER (WHERE status = 'AWAITING_RECONCILIATION')::bigint,
			count(*) FILTER (WHERE status = 'CLAIMED' AND lease_expires_at IS NOT NULL AND lease_expires_at <= $1)::bigint
		FROM billing_jobs`, now).Scan(&queued, &claimed, &waitingRetry, &awaitingRec, &expiredLeases)
	cycStats, _ := s.reportsQ().GetBillingSummaryMetrics(ctx, walletdb.GetBillingSummaryMetricsParams{HasMerchant: false})
	return map[string]any{
		"now_utc": now,
		"jobs": map[string]int64{
			"queued":                  queued,
			"claimed":                 claimed,
			"waiting_retry":           waitingRetry,
			"awaiting_reconciliation": awaitingRec,
			"expired_leases":          expiredLeases,
		},
		"cycles": cycStats,
	}, nil
}

// AdminBillingReconciliation verifies recurring billing and ledger invariants (0 discrepancies when healthy).
func (s *Service) AdminBillingReconciliation(ctx context.Context) (map[string]any, error) {
	r, err := s.store.Reconcile(ctx)
	if err != nil {
		return nil, err
	}
	var paidMissingPay int64
	_ = s.store.Reports().QueryRow(ctx, `
		SELECT count(*)::bigint FROM invoices i
		WHERE i.status = 'PAID'
		  AND NOT EXISTS (
			SELECT 1 FROM payments p
			WHERE p.billing_cycle_id = i.billing_cycle_id AND p.status = 'SUCCEEDED' AND p.internal_transaction_id IS NOT NULL
		  )`).Scan(&paidMissingPay)
	var dupActiveCycles int64
	_ = s.store.Reports().QueryRow(ctx, `
		SELECT count(*)::bigint FROM (
			SELECT billing_cycle_id FROM payments
			WHERE billing_cycle_id IS NOT NULL AND status IN ('CREATED','PENDING','PROCESSING','SUCCEEDED')
			GROUP BY billing_cycle_id HAVING count(*) > 1
		) d`).Scan(&dupActiveCycles)
	return map[string]any{
		"ledger_reconciliation":    r,
		"paid_invoices_unbacked":   paidMissingPay,
		"duplicate_cycle_payments": dupActiveCycles,
		"healthy":                  len(r.Discrepancies) == 0 && paidMissingPay == 0 && dupActiveCycles == 0,
	}, nil
}
