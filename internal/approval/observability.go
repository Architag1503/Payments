package approval

import (
	"context"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// Low-cardinality Prometheus metrics (never label by user_id, merchant_id, request_id, or target_id).
var (
	metricRequestsCreated = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_approval_requests_created_total",
		Help: "Approval requests created, partitioned by operation_type and currency.",
	}, []string{"operation_type", "currency"})

	metricPendingRequests = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "paynest_approval_pending_requests",
		Help: "Current count of approval requests in PENDING_APPROVAL or IN_REVIEW state.",
	})

	metricOldestPendingAgeSeconds = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "paynest_approval_oldest_pending_age_seconds",
		Help: "Age in seconds of the oldest unapproved pending request.",
	})

	metricDecisionsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_approval_decisions_total",
		Help: "Submitted approval decisions, partitioned by operation_type and decision.",
	}, []string{"operation_type", "decision"})

	metricExpiredTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_approval_expired_total",
		Help: "Expired approval requests, partitioned by operation_type.",
	}, []string{"operation_type"})

	metricEscalatedTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_approval_escalated_total",
		Help: "Escalated approval requests, partitioned by operation_type.",
	}, []string{"operation_type"})

	metricApprovalDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "paynest_approval_duration_seconds",
		Help:    "Duration from request creation to final approval completion.",
		Buckets: []float64{1, 5, 30, 120, 600, 3600, 21600, 86400},
	}, []string{"operation_type"})

	metricStageCompletions = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_approval_stage_completions_total",
		Help: "Completed approval stages, partitioned by operation_type and stage_mode.",
	}, []string{"operation_type", "stage_mode"})

	metricExecutionsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_approval_executions_total",
		Help: "Approved execution outcomes, partitioned by operation_type and outcome.",
	}, []string{"operation_type", "outcome"})

	metricExecutionQueueLatency = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "paynest_approval_execution_queue_latency_seconds",
		Help:    "Latency from approval grant to financial execution completion.",
		Buckets: []float64{0.05, 0.25, 1, 5, 30, 120, 600},
	}, []string{"operation_type"})

	metricStuckWorkflows = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "paynest_approval_stuck_workflows",
		Help: "Count of approval executions awaiting dispatch > 5m or requiring manual review.",
	})

	metricIntegrityFailures = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_approval_integrity_failures_total",
		Help: "Detected approval request snapshot digest or HMAC verification failures.",
	}, []string{"operation_type"})

	metricDuplicatesPrevented = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_approval_duplicates_prevented_total",
		Help: "Duplicate decisions, requests, or executions blocked by idempotency/locking layers.",
	}, []string{"layer"})

	metricUnauthorizedAttempts = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_approval_unauthorized_attempts_total",
		Help: "Rejected maker-checker, revocation, self-approval, or cross-tenant attempts.",
	}, []string{"reason"})

	metricLeaseRecoveries = promauto.NewCounter(prometheus.CounterOpts{
		Name: "paynest_approval_lease_recoveries_total",
		Help: "Expired approval execution worker leases safely recovered.",
	})
)

func (s *Service) refreshOperationalGauges(ctx context.Context) {
	if s.store == nil || s.store.Pool() == nil {
		return
	}
	var pendingCnt, stuckCnt int64
	var oldestCreated *time.Time
	_ = s.store.Pool().QueryRow(ctx, `
		SELECT count(*)::bigint, min(created_at)
		FROM approval_requests
		WHERE status IN ('PENDING_APPROVAL', 'IN_REVIEW')`).Scan(&pendingCnt, &oldestCreated)
	metricPendingRequests.Set(float64(pendingCnt))
	var oldestAge float64
	if oldestCreated != nil {
		oldestAge = s.nowUTC().Sub(oldestCreated.UTC()).Seconds()
		if oldestAge < 0 {
			oldestAge = 0
		}
	}
	metricOldestPendingAgeSeconds.Set(oldestAge)

	_ = s.store.Pool().QueryRow(ctx, `
		SELECT count(*)::bigint
		FROM approval_execution_records
		WHERE status = 'REQUIRES_REVIEW'
		   OR (status IN ('QUEUED', 'EXECUTING') AND created_at < now() - interval '5 minutes')`).Scan(&stuckCnt)
	metricStuckWorkflows.Set(float64(stuckCnt))
}
