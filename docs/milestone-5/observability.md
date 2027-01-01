# Observability, Prometheus Metrics & Billing Alerts

Milestone 5 extends existing OpenTelemetry tracing, structured `slog` correlation IDs, Prometheus instrumentation, Grafana dashboarding (`deploy/grafana/dashboards/payments.json`), and Prometheus alert rules (`deploy/prometheus/alerts-billing.yml`).

## 1. Bounded Low-Cardinality Metrics (`internal/subscription/observability.go`)

No high-cardinality identifiers (`merchant_id`, `customer_id`, `subscription_id`, `invoice_id`) appear as metric labels.

| Metric Name | Type | Labels | Purpose |
|---|---|---|---|
| `paynest_subscriptions_created_total` | Counter | `interval`, `currency`, `has_trial` | Signup mix & trial adoption |
| `paynest_subscription_transitions_total` | Counter | `from`, `to` | Lifecycle state changes |
| `paynest_billing_cycles_total` | Counter | `billing_type`, `outcome` | Created & finalized cycles |
| `paynest_billing_duplicate_prevented_total` | Counter | `layer` | Duplicate cycle, fence, or payment blocks |
| `paynest_billing_job_duration_seconds` | Histogram | `outcome` | End-to-end job processing latency |
| `paynest_invoices_total` | Counter | `status`, `currency` | Invoice issuance & settlement |
| `paynest_subscription_payment_retries_total` | Counter | `failure_class`, `result` | Dunning retries & recoveries |
| `paynest_billing_lease_recoveries_total` | Counter | *(none)* | Expired worker lease recoveries |
| `paynest_billing_scheduler_lag_seconds` | Gauge | *(none)* | Age of oldest due `QUEUED`/`WAITING_RETRY` job |
| `paynest_subscription_ambiguous_outcomes_total` | Counter | `provider` | Charges held in `AWAITING_RECONCILIATION` |

## 2. Prometheus Alerting Rules (`deploy/prometheus/alerts-billing.yml`)

Loaded automatically via `deploy/prometheus/prometheus.yml` (`paynest_recurring_billing` group):

| Alert Rule | Condition Summary | Severity | Verified Live Compose State |
|---|---|---|---|
| `BillingSchedulerDownOrNoRuns` | `(absent(job_runs_total{exported_job="billing-scheduler"}) and absent(job_runs_total{job="billing-scheduler"})) or increase(succeeded[10m]) == 0` | `critical` | `health=ok state=inactive` |
| `BillingBacklogLagHigh` | `max(paynest_billing_scheduler_lag_seconds) > 300` (for 3m) | `warning` | `health=ok state=inactive` |
| `ExpiredBillingWorkerLeases` | `increase(paynest_billing_lease_recoveries_total[15m]) >= 3` | `warning` | `health=ok state=inactive` |
| `UnexpectedDuplicateBillingAttemptsPrevented` | `increase(paynest_billing_duplicate_prevented_total[15m]) >= 10` | `warning` | `health=ok state=inactive` |
| `HighRecurringPaymentFailureRate` | Failed cycles ratio `> 25%` over 10m | `critical` | `health=ok state=inactive` |
| `HighSubscriptionAmbiguousOutcomes` | `sum(increase(paynest_subscription_ambiguous_outcomes_total[10m])) >= 3` | `warning` | `health=ok state=inactive` |
| `RetryQueueGrowth` | `sum(increase(paynest_subscription_payment_retries_total{result="scheduled"}[15m])) > 25` | `warning` | `health=ok state=inactive` |
| `SubscriptionBillingReconciliationMismatch` | `max(reconciliation_discrepancies) > 0` | `critical` | `health=ok state=inactive` |

> [!NOTE]
> Live Compose verification caught that Prometheus default `honor_labels: false` renames `job="billing-scheduler"` exported by `internal/platform/jobs` to `exported_job="billing-scheduler"`. `BillingSchedulerDownOrNoRuns` matches both `exported_job` and `job` so alerting works identically under Compose and Kubernetes ServiceMonitors.
