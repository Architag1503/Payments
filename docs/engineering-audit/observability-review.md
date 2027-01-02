# Paynest — Observability, Prometheus & Grafana Review (`docs/engineering-audit/observability-review.md`)

**Audit Date:** 2027-01-02  
**Components Audited:** `deploy/prometheus/prometheus.yml`, `alerts-*.yml`, `deploy/grafana/dashboards/*.json`, `docker-compose.yml`, live `/metrics` across ports `8081`–`8085` & `9080`.

## 1. Fix D Resolution: Alert Rule Mounts & PromQL Validation

- **Compose Mount Gap Fixed**: `docker-compose.yml` previously mounted only 4 of the 6 alert files referenced in `deploy/prometheus/prometheus.yml`. Added read-only mounts for `./deploy/prometheus/alerts-dispute.yml:/etc/prometheus/alerts-dispute.yml:ro` and `./deploy/prometheus/alerts-intelligence.yml:/etc/prometheus/alerts-intelligence.yml:ro`.
- **Alert Expression & Label Defects Fixed**:
  1. `deploy/prometheus/alerts-escrow.yml`: Changed broken annotation placeholder `{{ $labels.check }}` to `{{ $labels.operation }}` to match `paynest_escrow_ledger_invariant_failures_total` label dimensions (`operation`).
  2. `deploy/prometheus/alerts-intelligence.yml`: Updated `FinancialIntelligenceWorkerStalled` to check both `exported_job="intelligence-worker"` and fallback `job="intelligence-worker"` cleanly, matching `alerts-dispute.yml`.
- **Static & Live Verification (`prom/prometheus:v3.15.1`)**:
  - `promtool check config /etc/prometheus/prometheus.yml`: `SUCCESS: 6 rule files found` (`43` total alert rules, `0` syntax errors):
    - `alerts-routing.yml` (`paynest_smart_routing`: 7 rules)
    - `alerts-billing.yml` (`paynest_recurring_billing`: 8 rules)
    - `alerts-escrow.yml` (`paynest_escrow_and_payouts`: 8 rules)
    - `alerts-approval.yml` (`paynest_approval_workflow`: 8 rules)
    - `alerts-dispute.yml` (`paynest_dispute_chargeback_management`: 7 rules)
    - `alerts-intelligence.yml` (`paynest_financial_intelligence`: 5 rules)
  - Live `GET http://localhost:9090/api/v1/rules`: All 6 groups loaded with `0` rule evaluation errors.
  - Live `GET http://localhost:9090/api/v1/targets`: All 6 targets (`wallet`, `auth`, `transfer`, `notification`, `webhook`, `gateway`) reported `health=up`.
  - Live alert trigger verification: `FinancialIntelligenceConsumerDeadLetters` accurately fired during pre-fix NATS projection retries (3 `dead_letter` events before `normalizeCategoryRefType` deployed), proving real end-to-end alerting functionality.

## 2. Live Metric & Grafana Dashboard Parity

- **Wallet `/metrics` (`http://localhost:8081/metrics`)**: Exposed **92 metric families** after E2E + k6 runs, including `paynest_analytics_*`, `paynest_approval_*`, `paynest_billing_*`, `paynest_dispute_*`, `paynest_escrow_*`, `paynest_payment_*`, `paynest_routing_*`, `outbox_lag_seconds`, `job_runs_total`, and `reconciliation_discrepancies 0`.
- **PromQL `Vec` Zero-Label Note**: Prometheus `CounterVec`/`HistogramVec` metrics with dynamic labels (such as `paynest_approval_integrity_failures_total`, `paynest_escrow_ledger_invariant_failures_total`, `paynest_analytics_reconciliation_exceptions_total`, `paynest_routing_provider_attempts_total`) only emit time series once incremented; their definitions and label sets were verified in Go metric declarations (`internal/*/observability.go`, `metrics.go`) while idle zero-failure counters legitimately remain absent until first event.
- **Grafana Provisioning (`http://localhost:3000`)**:
  - `GET /api/datasources`: `Prometheus` (`prometheus`) and `Jaeger` (`jaeger`) provisioned.
  - `GET /api/search`: Both `Payments` (`uid=payments`) and `Paynest — Financial Intelligence & Budgeting (Milestone 9)` (`uid=paynest-financial-intelligence`) loaded; JSON syntax re-verified cleanly across both dashboard files.
- **CI Integration**: `deployment-validation` job in `.github/workflows/ci.yml` executes `promtool check config` on every PR and push to `main`.
