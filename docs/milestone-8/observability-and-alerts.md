# Milestone 8 — Observability & Operational Alerts (`internal/dispute/observability.go`, `deploy/prometheus/alerts-dispute.yml`)

## 1. Prometheus Metrics (Low-Cardinality Only)
All metrics avoid high-cardinality labels (`merchant_id`, `customer_id`, `dispute_id`, `payment_id`, `evidence_id` are never emitted as metric labels; correlation stays in structured `slog` logs & OpenTelemetry spans):
- `paynest_disputes_created_total{category,reason,provider}`
- `paynest_dispute_transitions_total{from_status,to_status,category}`
- `paynest_dispute_outcomes_total{outcome,source,provider}`
- `paynest_dispute_financial_minor_total{adjustment_type,currency}`
- `paynest_dispute_evidence_operations_total{action,status,scan_status}`
- `paynest_dispute_evidence_submissions_total{provider,status}`
- `paynest_dispute_deadlines_events_total{event_type,deadline_type}`
- `paynest_dispute_reconciliation_mismatches_total{mismatch_type,provider}`
- `paynest_dispute_resolution_duration_seconds{outcome,category}`
- `paynest_dispute_security_denials_total{check}`

## 2. Prometheus Alert Rules (`deploy/prometheus/alerts-dispute.yml`)
Loaded in `deploy/prometheus/prometheus.yml` under group `paynest_dispute_chargeback_management`:
- `DisputeEvidenceDeadlineApproaching`
- `DisputeDeadlinesExpiredOverdue`
- `DisputeEvidenceSubmissionFailures`
- `DisputeReconciliationMismatchesDetected`
- `DisputeChargebackVolumeSpike`
- `DisputeWorkerDownOrStalled`
- `DisputeSecurityDenialsSpike`
