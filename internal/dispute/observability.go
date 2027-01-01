package dispute

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"go.opentelemetry.io/otel"
)

var tracer = otel.Tracer("github.com/fiston-user/payments/internal/dispute")

// Low-cardinality Prometheus metrics ONLY (zero customer_id, merchant_id, dispute_id,
// payment_id, or evidence_id labels).
var (
	metricDisputesTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_disputes_created_total",
		Help: "Total disputes created or ingested by category, normalized reason, and provider.",
	}, []string{"category", "reason", "provider"})

	metricDisputesTransitionTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_dispute_transitions_total",
		Help: "Total validated dispute lifecycle transitions by from_status and to_status.",
	}, []string{"from_status", "to_status", "category"})

	metricDisputeOutcomesTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_dispute_outcomes_total",
		Help: "Resolved dispute outcomes by outcome, source, and provider.",
	}, []string{"outcome", "source", "provider"})

	metricDisputeFinancialAmount = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_dispute_financial_minor_total",
		Help: "Financial adjustment minor units posted by adjustment_type and currency.",
	}, []string{"adjustment_type", "currency"})

	metricEvidenceOperationsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_dispute_evidence_operations_total",
		Help: "Dispute evidence lifecycle operations by action, status, and malware scan status.",
	}, []string{"action", "status", "scan_status"})

	metricSubmissionTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_dispute_evidence_submissions_total",
		Help: "Provider evidence submissions by provider and status.",
	}, []string{"provider", "status"})

	metricDeadlinesTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_dispute_deadlines_events_total",
		Help: "Deadline processing events by event_type (warning_sent, escalated, expired) and deadline_type.",
	}, []string{"event_type", "deadline_type"})

	metricReconMismatchTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_dispute_reconciliation_mismatches_total",
		Help: "Reconciliation mismatches detected by mismatch_type and provider.",
	}, []string{"mismatch_type", "provider"})

	metricResolutionDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "paynest_dispute_resolution_duration_seconds",
		Help:    "Wall-clock duration from dispute creation to resolution by outcome.",
		Buckets: []float64{60, 300, 3600, 21600, 86400, 259200, 604800, 2592000},
	}, []string{"outcome", "category"})

	metricSecurityEventsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_dispute_security_denials_total",
		Help: "Dispute security/RBAC/integrity denials by check type.",
	}, []string{"check"})
)
