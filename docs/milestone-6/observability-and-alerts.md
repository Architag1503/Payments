# Milestone 6 — Observability, Metrics & Alerts

Implemented in [observability.go](file:///A:/GolangProjects/Payments/payments/internal/escrow/observability.go) and [alerts-escrow.yml](file:///A:/GolangProjects/Payments/payments/deploy/prometheus/alerts-escrow.yml), wired into [prometheus.yml](file:///A:/GolangProjects/Payments/payments/deploy/prometheus/prometheus.yml).

---

## 1. Prometheus Metrics (Zero High-Cardinality Labels)
Strictly avoids customer IDs, wallet IDs, escrow IDs, payment IDs, or beneficiary IDs in Prometheus label sets:

| Metric Name | Type | Labels | Purpose |
|---|---|---|---|
| `paynest_escrows_created_total` | CounterVec | `currency`, `funding_mode` | Total escrow arrangements created |
| `paynest_escrow_transitions_total` | CounterVec | `from_status`, `to_status` | State machine lifecycle transitions |
| `paynest_escrow_held_minor` | GaugeVec | `currency` | Total held funds across active escrows |
| `paynest_escrow_awaiting_release_minor` | GaugeVec | `currency` | Remaining eligible unreleased/unrefunded balance |
| `paynest_escrow_released_minor_total` | CounterVec | `currency`, `release_type` | Cumulative minor units released (`full`, `partial`, `dispute_resolution`) |
| `paynest_escrow_refunded_minor_total` | CounterVec | `currency`, `refund_type` | Cumulative minor units refunded |
| `paynest_split_allocations_created_total` | CounterVec | `currency`, `settlement_mode` | Split allocation rows persisted (`wallet`, `provider_payout`, `platform_fee`) |
| `paynest_payouts_total` | CounterVec | `provider`, `currency`, `status` | Beneficiary payout state transitions (`SUCCEEDED`, `FAILED`, `REVERSED`, etc.) |
| `paynest_payouts_pending` | Gauge | — | External payouts in non-terminal state |
| `paynest_payout_oldest_pending_age_seconds` | Gauge | — | Age in seconds of oldest pending external payout |
| `paynest_escrow_oldest_open_age_seconds` | Gauge | — | Age in seconds of oldest active held/pending/disputed escrow |
| `paynest_payout_unknown_outcomes_total` | CounterVec | `provider` | Payout requests returning ambiguous timeout requiring status verification |
| `paynest_payout_retries_total` | CounterVec | `provider`, `result` | Retry executions partitioned by outcome |
| `paynest_payout_lease_recoveries_total` | Counter | — | Crashed worker leases recovered by fencing sweeper |
| `paynest_escrow_duplicates_prevented_total` | CounterVec | `layer` | Blocked replays across state guards, hold idempotency, or webhooks |
| `paynest_escrow_reconciliation_mismatches_total` | CounterVec | `check` | Discrepancies caught during reconciliation sweeps |
| `paynest_escrow_ledger_invariant_failures_total` | CounterVec | `operation` | Balance or double-entry conservation discrepancies |

---

## 2. Structured Logging & Distributed Tracing
- All escrow mutations propagate OpenTelemetry trace contexts (`telemetry.Carry(ctx)` onto `payments`, `outbox`, NATS messages, and HTTP `httpx.Observe`) and `correlation_id` (`httpx.RequestIDFrom(ctx)`) into `escrow_events` and `audit_log`.
- Structured `slog` messages mask sensitive error details with `provider.RedactSensitive(...)`.

---

## 3. Operational Alert Rules ([alerts-escrow.yml](file:///A:/GolangProjects/Payments/payments/deploy/prometheus/alerts-escrow.yml))
- **`LongRunningPendingPayouts`** (warning): `max(paynest_payout_oldest_pending_age_seconds) > 600` for 5m.
- **`ExpiredPayoutWorkerLeases`** (warning): `increase(paynest_payout_lease_recoveries_total[15m]) >= 3`.
- **`EscrowReconciliationMismatches`** (critical): `reconciliation_discrepancies > 0` or `increase(paynest_escrow_reconciliation_mismatches_total[15m]) > 0`.
- **`EscrowLedgerInvariantViolations`** (critical): `increase(paynest_escrow_ledger_invariant_failures_total[15m]) > 0`.
- **`StuckEscrowWorkflows`** (warning): `max(paynest_escrow_oldest_open_age_seconds) > 604800` (7 days).
- **`EscrowWorkerDownOrStalled`** (critical): No successful `escrow-worker` leader run observed within 10m.
- **`RepeatedPayoutProviderFailures`** (critical): Failure ratio `> 25%` over 10m by provider.
- **`UnknownPayoutOutcomesSpike`** (critical): `increase(paynest_payout_unknown_outcomes_total[15m]) >= 2`.
