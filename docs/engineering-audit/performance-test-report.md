# Paynest — Performance & Load Test Report (`docs/engineering-audit/performance-test-report.md`)

**Audit Date:** 2027-01-02  
**Target Environment:** Full 6-service Docker Compose stack (`docker compose --profile app up -d --build --wait`) with `GATEWAY_IP_LIMIT=1000`, `GATEWAY_USER_LIMIT=1000`, `TRANSFER_RISK_MAX_COUNT=1000`.  
**Runner:** `grafana/k6:2.4.0` targeting `http://host.docker.internal:8080`.

## 1. Fix C Improvements Made

1. Added dedicated `Makefile` target `loadtest-intelligence:` (`docker run ... grafana/k6:2.4.0 run /loadtest/intelligence.js`).
2. Updated `loadtest-up:` and `.github/workflows/ci.yml` (`loadtest-transfers` and `loadtest-intelligence` jobs) to inject `GATEWAY_USER_LIMIT=1000` alongside `GATEWAY_IP_LIMIT=1000` and `TRANSFER_RISK_MAX_COUNT=1000`.
3. Aligned `internal/gateway/proxy.go` `ResponseHeaderTimeout` from `10s` to `1m` (`time.Minute`) to match gateway `reportTimeout` (`60s`) for analytics & CSV export routes.
4. Added explicit `p(95)`/`p(99)` duration thresholds for `spending`, `categories`, and `concurrent_transfer` in `loadtest/intelligence.js` so every endpoint reports complete percentiles (eliminating prior `n/a` summary entries).

## 2. Live k6 Benchmark Results — Core Transfers (`loadtest/transfers.js`)

| Metric | Observed Value | Threshold / Status |
|---|---|---|
| Scenario | Up to `40.00 iters/s` for `1m30s` (20–100 VUs) | Completed cleanly |
| Total iterations | `2,775` | `EXIT=0` |
| Error rate (`http_req_failed{name:transfer}`) | `0.00%` | **PASS** (`< 1%`) |
| `checks` pass rate | `100%` | **PASS** (`> 99%`) |
| Latency (`p50` / `p95` / `p99` / `max`) | `9 ms` / `59 ms` / `108 ms` / `389 ms` | **PASS** (`p95 < 200ms`, `p99 < 500ms`) |

## 3. Live k6 Benchmark Results — Financial Intelligence (`loadtest/intelligence.js`)

Runs two concurrent scenarios against `30` isolated tenants: `analytics_queries` (ramping up to `30 iters/s` for `55s`, 20–80 VUs) + `concurrent_ingestion` (`5 iters/s` concurrent wallet transfers for `55s`), plus setup verification of **idempotent savings contribution replay** (`goal.saved_amount_minor === 50000`, matching `contribution.id`).

| Workload / Endpoint | `p50` | `p95` | `p99` | `max` | Error Rate | Threshold Status |
|---|---|---|---|---|---|---|
| Overall run (`1,610` iters, `10,164` reqs) | — | — | — | — | `0.00%` | **100.00% checks pass (`165.2 req/s`)** |
| `overview` (`GET /v1/analytics/overview`) | `5.9 ms` | `33.4 ms` | `70.6 ms` | `127.4 ms` | `0.00%` | **PASS** (`p95 < 250ms`, `p99 < 500ms`) |
| `cash_flow` (`GET /v1/analytics/cash-flow`) | `6.3 ms` | `18.5 ms` | `37.8 ms` | `82.8 ms` | `0.00%` | **PASS** (`p95 < 300ms`, `p99 < 600ms`) |
| `transactions` (`GET /v1/analytics/transactions`) | `7.3 ms` | `21.7 ms` | `50.3 ms` | `140.2 ms` | `0.00%` | **PASS** (`p95 < 300ms`, `p99 < 600ms`) |
| `spending` (`GET /v1/analytics/spending`) | `6.7 ms` | `13.8 ms` | `27.7 ms` | `66.2 ms` | `0.00%` | **PASS** (`p95 < 300ms`, `p99 < 600ms`) |
| `categories` (`GET /v1/analytics/categories`) | `5.1 ms` | `10.6 ms` | `22.1 ms` | `86.0 ms` | `0.00%` | **PASS** (`p95 < 300ms`, `p99 < 600ms`) |
| `budget_progress` (`GET /v1/budgets/{id}/progress`) | `9.0 ms` | `16.1 ms` | `37.3 ms` | `100.5 ms` | `0.00%` | **PASS** (`p95 < 250ms`, `p99 < 500ms`) |
| `goal_progress` (`GET /v1/savings-goals/{id}`) | `5.4 ms` | `9.9 ms` | `32.0 ms` | `78.4 ms` | `0.00%` | **PASS** (`p95 < 250ms`, `p99 < 500ms`) |
| `export_csv` (`GET /v1/analytics/export?format=csv`) | `5.7 ms` | `10.4 ms` | `35.2 ms` | `108.7 ms` | `0.00%` | **PASS** (`p95 < 600ms`, `p99 < 1200ms`) |
| `concurrent_transfer` (`POST /v1/transfers`) | `7.1 ms` | `30.4 ms` | `70.6 ms` | `96.8 ms` | `0.00%` | **PASS** (`p95 < 400ms`, `p99 < 800ms`) |

Post-loadtest Postgres state check: `wallet` read model contained `13,814` projected `analytics_transaction_facts` (`6,986` processed events); `transfer` DB contained `9,453` completed transfers, `65` reversed, `259` failed (`reconciliation_discrepancies 0`).
