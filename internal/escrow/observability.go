package escrow

import (
	"context"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// Low-cardinality Prometheus metrics (never include customer_id, escrow_id, payment_id, or beneficiary_id labels).
var (
	metricEscrowsCreated = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_escrows_created_total",
		Help: "Escrow arrangements created, by currency and funding model.",
	}, []string{"currency", "funding_mode"})

	metricEscrowTransitions = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_escrow_transitions_total",
		Help: "Escrow arrangement lifecycle transitions.",
	}, []string{"from_status", "to_status"})

	metricEscrowHeldMinor = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "paynest_escrow_held_minor",
		Help: "Current total funds held in escrow arrangements, by currency.",
	}, []string{"currency"})

	metricEscrowAwaitingReleaseMinor = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "paynest_escrow_awaiting_release_minor",
		Help: "Current remaining funds eligible for release across held escrows, by currency.",
	}, []string{"currency"})

	metricEscrowReleasedMinor = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_escrow_released_minor_total",
		Help: "Cumulative minor units released from escrow, by currency and release_type.",
	}, []string{"currency", "release_type"})

	metricEscrowRefundedMinor = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_escrow_refunded_minor_total",
		Help: "Cumulative minor units refunded from escrow, by currency and refund_type.",
	}, []string{"currency", "refund_type"})

	metricSplitAllocationsCreated = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_split_allocations_created_total",
		Help: "Split allocations persisted, by currency and settlement_mode.",
	}, []string{"currency", "settlement_mode"})

	metricPayoutsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_payouts_total",
		Help: "Payout instruction outcomes, by provider, currency, and status.",
	}, []string{"provider", "currency", "status"})

	metricPayoutsPending = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "paynest_payouts_pending",
		Help: "Number of external payout instructions awaiting dispatch or confirmation.",
	})

	metricPayoutUnknownOutcomes = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_payout_unknown_outcomes_total",
		Help: "Payout requests resulting in ambiguous/unknown upstream outcomes.",
	}, []string{"provider"})

	metricPayoutRetries = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_payout_retries_total",
		Help: "Payout execution retry attempts, by provider and result.",
	}, []string{"provider", "result"})

	metricPayoutLeaseRecoveries = promauto.NewCounter(prometheus.CounterOpts{
		Name: "paynest_payout_lease_recoveries_total",
		Help: "Expired payout worker leases safely recovered.",
	})

	metricEscrowDuplicatesPrevented = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_escrow_duplicates_prevented_total",
		Help: "Duplicate escrow, release, refund, or payout executions blocked.",
	}, []string{"layer"})

	metricEscrowOldestOpenAgeSeconds = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "paynest_escrow_oldest_open_age_seconds",
		Help: "Age in seconds of the oldest active held escrow or pending payout.",
	})

	metricPendingPayoutAgeSeconds = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "paynest_payout_oldest_pending_age_seconds",
		Help: "Age in seconds of the oldest non-settled external payout instruction.",
	})

	metricEscrowReconciliationMismatches = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_escrow_reconciliation_mismatches_total",
		Help: "Reconciliation discrepancies detected across escrow/split/payout invariants, by check name.",
	}, []string{"check"})

	metricEscrowLedgerInvariantFailures = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_escrow_ledger_invariant_failures_total",
		Help: "Double-entry ledger invariant failures encountered during escrow operations, by operation.",
	}, []string{"operation"})
)

// refreshOperationalGauges queries aggregate held/pending metrics without high-cardinality labels.
func (s *Service) refreshOperationalGauges(ctx context.Context) {
	if s.store == nil || s.store.Pool() == nil {
		return
	}
	rows, err := s.store.Pool().Query(ctx, `
		SELECT currency,
		       coalesce(sum(held_amount), 0)::bigint,
		       coalesce(sum(funded_amount - released_amount - refunded_amount - pending_release_amount - pending_refund_amount), 0)::bigint
		FROM escrow_arrangements
		WHERE status IN ('HELD', 'PARTIALLY_RELEASED', 'PARTIALLY_REFUNDED', 'RELEASE_PENDING', 'REFUND_PENDING', 'DISPUTED')
		GROUP BY currency`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var cur string
			var held, rem int64
			if rows.Scan(&cur, &held, &rem) == nil {
				metricEscrowHeldMinor.WithLabelValues(cur).Set(float64(held))
				metricEscrowAwaitingReleaseMinor.WithLabelValues(cur).Set(float64(rem))
			}
		}
	}

	var pendingCnt int64
	var oldestEscrowSec, oldestPayoutSec float64
	_ = s.store.Pool().QueryRow(ctx, `
		SELECT count(*)::bigint,
		       coalesce(extract(epoch FROM now() - min(created_at)), 0)::float8
		FROM payout_instructions
		WHERE settlement_mode = 'provider_payout'
		  AND status IN ('NOT_STARTED', 'QUEUED', 'PROCESSING', 'PENDING', 'FAILED', 'UNKNOWN', 'REQUIRES_RECONCILIATION')`).
		Scan(&pendingCnt, &oldestPayoutSec)
	metricPayoutsPending.Set(float64(pendingCnt))
	metricPendingPayoutAgeSeconds.Set(oldestPayoutSec)

	var oldestCreated *time.Time
	_ = s.store.Pool().QueryRow(ctx, `
		SELECT min(created_at)
		FROM escrow_arrangements
		WHERE status IN ('HELD', 'PARTIALLY_RELEASED', 'PARTIALLY_REFUNDED', 'DISPUTED', 'RELEASE_PENDING', 'REFUND_PENDING')`).
		Scan(&oldestCreated)
	if oldestCreated != nil {
		oldestEscrowSec = s.nowUTC().Sub(oldestCreated.UTC()).Seconds()
		if oldestEscrowSec < 0 {
			oldestEscrowSec = 0
		}
	}
	metricEscrowOldestOpenAgeSeconds.Set(oldestEscrowSec)
}
