# Milestone 5 Verification & Testing Report

All tests, benchmarks, race checks, live Neon verification, and live 6-service Docker Compose checks below were executed after all code and migration edits on branch `feature/milestone-5-subscriptions`.

## 1. Automated Unit, Integration & Race Tests

| Check | Environment | Outcome | Observed Runtime |
|---|---|---|---|
| `go test -v -count=1 ./internal/subscription` | Docker Testcontainers (PG 17 + Redis 8, post-v16 migration) | **PASS** (all 8 test functions passed) | `8.731s` |
| `go test -race -short -count=1 ./internal/subscription ./internal/routing ./internal/checkout ./internal/gateway` | Windows amd64 + 64-bit UCRT64 GCC (`CGO_ENABLED=1`) | **PASS** (0 data races) | `6.856s` / `7.029s` / `6.867s` / `1.156s` |
| `go test -race -v -count=1 ./internal/subscription` | Docker Testcontainers + `-race` (concurrent 8-worker scheduler & crash recovery) | **PASS** (0 data races) | `16.645s` |
| `go test -p 1 -count=1 ./...` | Full Go module suite across all services (`auth`, `checkout`, `gateway`, `notification`, `routing`, `subscription`, `transfer`, `wallet`, `webhook`) | **PASS** (every package `ok`) | `1m49s` total |

### Verified `internal/subscription` Test Functions

- `TestCalendarBoundariesAndLeapYears` — PASS (`0.00s`)
- `TestProrationExactMinorUnitArithmetic` — PASS (`0.00s`)
- `TestTaxAndRetryEvaluation` — PASS (`0.00s`)
- `TestMilestone5ScenariosAB_LifecycleRenewalPriceSnapshot` — PASS (`0.35s`)
- `TestMilestone5ScenariosCD_ConcurrentSchedulerAndCrashRecovery` — PASS (`0.35s`)
- `TestMilestone5ScenariosEF_FailureDunningFailoverAndAmbiguousWebhook` — PASS (`0.41s`)
- `TestMilestone5ScenariosGHI_CancelProrationCatchupAndSecurityRBAC` — PASS (`0.37s`)
- `TestMilestone5WalletAutoDebitStaleFenceAndRetryExhaustion` — PASS (`0.42s`)

## 2. Live Neon Cloud Integration (`NEON_E2E=1`)

Command: `NEON_E2E=1 go -C payments test -v -count=1 ./internal/neone2e -run TestNeonIntegration`
- **Outcome**: **PASS** (`59.43s` test, `59.896s` package total).
- **Schema Versions Over TLS 1.3**:
  - `wallet`: `schema_version=16`, `dirty=false`
  - `auth`: `schema_version=4`, `dirty=false`
  - `transfer`: `schema_version=5`, `dirty=false`
  - `notification`: `schema_version=1`, `dirty=false`
  - `webhook`: `schema_version=2`, `dirty=false`
- **Verified Security & Integrity**:
  - Cross-DB isolation (`wallet_app` -> `auth` refused `SQLSTATE 42501`).
  - Append-only enforcement (`UPDATE`/`DELETE` refused with `SQLSTATE 42501` on `invoice_line_items`, `billing_attempts`, `subscription_events`, `routing_decisions`, `entries`, `transactions`, `audit_log`).
  - Direct connection `jobs.Elector` advisory lock acquisition & Neon Object Storage presigned/RBAC roundtrip.

## 3. Live 6-Service Docker Compose & Prometheus Verification

- **Compose Stack (`docker compose --profile app up -d --build --wait`)**: All 6 Go services, 5 migrate containers, PostgreSQL, Redis, NATS, Prometheus, Grafana, Jaeger, and Mailpit started healthy (`exit 0`).
- **End-to-End API Script (`scripts/milestone5-demo.ps1`)**:
  - Created plan (`49900 INR`), authorized recurring card mandate, created subscription -> `status=ACTIVE`, invoice `PAID`.
  - Executed immediate plan upgrade (`99900 INR`) -> computed `proration.net_amount_minor=50000`, settled proration invoice `PAID`.
  - Verified merchant wallet double-entry balance = `99900 INR`, `subscriptions.active_count = 1`, `/v1/admin/billing/reconciliation` `healthy = True`.
- **Scheduled Jobs & Prometheus Rules**:
  - `job_runs` confirmed periodic `billing-scheduler` and `reconcile` (`{"checks": 8, "discrepancies": []}`) succeeded.
  - Prometheus `/api/v1/rules` verified all 8 alert rules in `paynest_recurring_billing` (`health=ok`, `state=inactive`).

## 4. Benchmark Measurements

Hardware: 12th Gen Intel(R) Core(TM) i5-12500H, Windows `amd64`, `-short -bench=. -benchmem`:

| Benchmark | Iterations | Latency | Bytes / Op | Allocs / Op |
|---|---|---|---|---|
| `BenchmarkCalendarPeriodAt-16` | `19,848,718` | `57.67 ns/op` | `0 B/op` | `0` |
| `BenchmarkProrationCalculation-16` | `3,295,159` | `426.2 ns/op` | `304 B/op` | `8` |
| `BenchmarkRetryDecisionEvaluation-16` | `20,631,352` | `53.86 ns/op` | `24 B/op` | `1` |
| `BenchmarkEngineEvaluatePriority-16` | `41,088` | `33.13 us/op` | `21,204 B/op` | `169` |
| `BenchmarkEngineEvaluateWeighted-16` | `27,670` | `40.31 us/op` | `28,161 B/op` | `179` |
| `BenchmarkEngineEvaluateHybrid-16` | `34,130` | `38.81 us/op` | `21,545 B/op` | `184` |
| `BenchmarkEngineEvaluateConcurrentHybrid-16` | `36,690` | `38.09 us/op` | `22,476 B/op` | `188` |
| `BenchmarkMetricsSnapshotForScoped-16` | `198,813` | `5.09 us/op` | `6,592 B/op` | `201` |
