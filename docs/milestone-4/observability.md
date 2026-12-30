# Observability, Metrics & Alerting

## 1. Prometheus Metrics (`internal/routing/metrics.go`, `circuit.go`)

All metrics use bounded low-cardinality labels (never `payment_id` or `merchant_id`):

| Metric Name | Type | Labels | Description |
|---|---|---|---|
| `paynest_routing_decisions_total` | Counter | `strategy, provider, currency, method` | Total routing decisions made |
| `paynest_routing_decision_duration_seconds` | Histogram | `strategy` | Synchronous routing evaluation latency |
| `paynest_routing_no_eligible_total` | Counter | `currency, method` | Requests rejected with no eligible provider |
| `paynest_routing_provider_attempts_total` | Counter | `provider, method, status, failure_class` | Outbound provider attempts and classified errors |
| `paynest_routing_provider_latency_ms` | Histogram | `provider, method` | Upstream provider latency distribution (ms) |
| `paynest_routing_failovers_total` | Counter | `from_provider, to_provider, failure_class` | Safe cross-provider failovers executed |
| `paynest_routing_provider_retries_total` | Counter | `provider, method` | Intra-provider transient retries executed |
| `paynest_routing_unknown_outcomes_total` | Counter | `provider` | Ambiguous timeouts held in `PROCESSING` |
| `paynest_provider_circuit_transitions_total` | Counter | `provider, from, to` | Circuit breaker state transitions (`CLOSED`/`OPEN`/`HALF_OPEN`) |
| `paynest_provider_circuit_state` | Gauge | `provider` | Live circuit state (`0=CLOSED`, `1=HALF_OPEN`, `2=OPEN`) |
| `reconciliation_discrepancies` | Gauge | *(none)* | Latest reconciliation discrepancy count |

---

## 2. Distributed Tracing & Correlation IDs

- Gateway attaches/propagates `X-Request-ID` (`httpx.RequestID`) and OpenTelemetry W3C `traceparent` spans (`httpx.Observe`) across HTTP requests to `wallet` and `webhook`.
- `RoutingRequest.CorrelationID` records `X-Request-ID` directly into immutable `routing_decisions.correlation_id`.
- `payments.trace_context` and `outbox.trace_context` propagate trace context across async NATS JetStream publishing (`telemetry.Carry`).

---

## 3. Alert Rules & Grafana Dashboard

- **Prometheus Alerts:** [`deploy/prometheus/alerts-routing.yml`](../../deploy/prometheus/alerts-routing.yml) defines 7 production alert rules loaded via [`deploy/prometheus/prometheus.yml`](../../deploy/prometheus/prometheus.yml):
  1. `ProviderFailureRateSpike` (>25% non-customer error rate over 5m)
  2. `CircuitBreakerRepeatedlyOpening` (>=3 transitions to `OPEN` in 15m)
  3. `NoEligibleProviderEvents` (`paynest_routing_no_eligible_total > 0`)
  4. `HighUnknownPaymentOutcomes` (>=3 `unknown` outcomes in 10m)
  5. `AbnormalRoutingDistribution` (>95% concentration on a single provider over 15m)
  6. `HighProviderLatencyP95` (P95 > 2500 ms for 3m)
  7. `ReconciliationDiscrepancyDetected` (`reconciliation_discrepancies > 0`)
- **Grafana Dashboard:** [`deploy/grafana/dashboards/payments.json`](../../deploy/grafana/dashboards/payments.json) adds panels for **Routed traffic by provider**, **Provider P95 latency (ms)**, and **Circuit breaker states**.
