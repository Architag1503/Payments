# Milestone 7 — Observability & Alerts

## 1. Prometheus Metrics (`internal/approval/observability.go`)

All approval workflow metrics strictly avoid high-cardinality labels (no `user_id`, `merchant_id`, `request_id`, `payment_id`, or `target_id`):

| Metric | Type | Labels | Purpose |
|---|---|---|---|
| `paynest_approval_requests_created_total` | Counter | `operation_type`, `currency` | Tracks approval request volume by operation & ISO currency. |
| `paynest_approval_pending_requests` | Gauge | — | Real-time count of `PENDING_APPROVAL` / `IN_REVIEW` requests. |
| `paynest_approval_oldest_pending_age_seconds` | Gauge | — | SLA age of the oldest waiting approval request. |
| `paynest_approval_decisions_total` | Counter | `operation_type`, `decision` | `APPROVE` / `REJECT` submission throughput. |
| `paynest_approval_expired_total` | Counter | `operation_type` | Requests expired due to TTL lapse. |
| `paynest_approval_escalated_total` | Counter | `operation_type` | Requests escalated manually or via timeout policy. |
| `paynest_approval_duration_seconds` | Histogram | `operation_type` | End-to-end approval decision time from creation to quorum satisfaction. |
| `paynest_approval_stage_completions_total` | Counter | `operation_type`, `stage_mode` | Stage transitions across sequential/parallel models. |
| `paynest_approval_executions_total` | Counter | `operation_type`, `outcome` | Execution outcomes (`succeeded`, `failed`, `requires_review`, `retry_scheduled`). |
| `paynest_approval_execution_queue_latency_seconds` | Histogram | `operation_type` | Dispatch latency between approval grant and originating execution completion. |
| `paynest_approval_stuck_workflows` | Gauge | — | Executions in `REQUIRES_REVIEW` or uncompleted > 5 minutes. |
| `paynest_approval_integrity_failures_total` | Counter | `operation_type` | SHA-256/HMAC snapshot or live target verification mismatches. |
| `paynest_approval_duplicates_prevented_total` | Counter | `layer` | Idempotent & unique constraint blocks (`request_idempotency`, `decision_idempotency`, `stage_duplicate`, `fencing_token`, `open_digest_dedup`). |
| `paynest_approval_unauthorized_attempts_total` | Counter | `reason` | Blocked security bypasses (`maker_checker`, `revoked_membership`, `service_account`, `self_privilege_escalation`, `beneficiary_self_approval`, `policy_creator_self_approval`). |
| `paynest_approval_lease_recoveries_total` | Counter | — | Crashed execution worker leases safely recovered. |

## 2. Prometheus Alerting Rules

Configured in [alerts-approval.yml](file:///A:/GolangProjects/Payments/payments/deploy/prometheus/alerts-approval.yml) and loaded into [prometheus.yml](file:///A:/GolangProjects/Payments/payments/deploy/prometheus/prometheus.yml):
1. `ApprovalBacklogHigh`
2. `LongRunningPendingApprovals`
3. `ExpiredApprovalWorkerLeases`
4. `RepeatedApprovalExecutionFailures`
5. `UnauthorizedApprovalAttemptsSpike`
6. `ApprovalIntegrityValidationMismatch` (critical immediate security alert)
7. `ApprovedRequestsStuckOrNotDispatched`
8. `ApprovalWorkerDownOrStalled`

Structured correlation uses `X-Request-ID`, OpenTelemetry W3C `traceparent` spans, and DB `correlation_id` in `approval_decisions` and `approval_audit_events`.
