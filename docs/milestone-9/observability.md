# Financial Intelligence Observability (Metrics, Traces, Dashboards & Alerts)

Implemented in [observability.go](file:///A:/GolangProjects/Payments/payments/internal/intelligence/observability.go), [financial-intelligence.json](file:///A:/GolangProjects/Payments/payments/deploy/grafana/dashboards/financial-intelligence.json), and [alerts-intelligence.yml](file:///A:/GolangProjects/Payments/payments/deploy/prometheus/alerts-intelligence.yml).

## 1. Prometheus Metrics (`wallet` `/metrics` Endpoint)
All labels strictly avoid high-cardinality fields (`tenant_id`, `user_id`, `payment_id`):
- `paynest_analytics_events_processed_total{stream, status}` — `processed`, `duplicate_skipped`, `ignored`, `dead_letter`
- `paynest_analytics_facts_inserted_total{source_type, status}` — Normalized transaction facts inserted
- `paynest_analytics_categorizations_total{source}` — Breakdown across `user_override`, `tenant_rule`, `verified_merchant`, `system_rule`, `ai_classifier`, `uncategorized`
- `paynest_analytics_budget_alerts_total{threshold}` — Deduplicated threshold notifications emitted
- `paynest_analytics_savings_contributions_total{mode}` — `tracking_only` vs `wallet_transfer`
- `paynest_analytics_backfill_facts_total{outcome}` — `inserted` vs `skipped_duplicate`
- `paynest_analytics_reconciliation_exceptions_total{mismatch_type, severity}` — Read-model discrepancy alerts
- `paynest_analytics_query_duration_seconds{endpoint}` — Histogram across all analytics read routes
- `paynest_analytics_consumer_lag_seconds{stream}` — Age of latest processed domain event

## 2. Distributed Tracing & Alert Rules
- JetStream consumer spans in [consumer.go](file:///A:/GolangProjects/Payments/payments/internal/intelligence/consumer.go) propagate OpenTelemetry W3C `TraceContext` from `outbox` relay message headers (`telemetry.Extract`) seamlessly into `wallet` spans.
- [prometheus.yml](file:///A:/GolangProjects/Payments/payments/deploy/prometheus/prometheus.yml) loads `alerts-intelligence.yml`, alerting on dead letters, high consumer lag (`> 60s`), reconciliation exceptions (`> 0`), query P95 latency (`> 500ms`), and stalled `intelligence-worker` sweeps.
