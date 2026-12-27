# 14 — Performance

## Optimizations Introduced in Episode 22 (`f79c4c6`)
1. **Gateway Reverse-Proxy Buffer Pool (`internal/gateway/proxy.go`)**:
   - Added a shared `sync.Pool` of `32 KiB` byte slices (`BufferPool`) on `httputil.ReverseProxy` to eliminate per-request copy buffer allocations on proxied responses (`auth`, `transfer`, `webhook`, `wallet` FX/CSV).
   - Observed benchmark (`go test -bench=BenchmarkProxy -benchmem -count=3 ./internal/gateway/...`, 12th Gen Intel i5-12500H, `windows/amd64`):
     - Run 1: `4,255` iterations, `270,534 ns/op`, `18,090 B/op`, `130 allocs/op`
     - Run 2: `3,958` iterations, `254,940 ns/op`, `18,052 B/op`, `130 allocs/op`
     - Run 3: `3,873` iterations, `322,143 ns/op`, `18,040 B/op`, `130 allocs/op`
   - *(Note: `BenchmarkProxy` did not exist prior to `f79c4c6`, so direct before/after comparison on that benchmark is not available without adding code to `ep21`.)*
2. **Covering Index for Statements (`db/wallet/migrations/000010_entries_by_time.up.sql`)**:
   - `CREATE INDEX CONCURRENTLY entries_account_id_created_at_idx ON entries (account_id, created_at, id) INCLUDE (direction, amount);`
   - Serves time-ordered CSV statements and historical balance sums via index-only scans without visiting heap pages, verified by `TestStatementPages` (`1,001` deposits with identical timestamps) and `loadtest/statement.sql`.
3. **Report Pool Bulkhead (`cmd/wallet/config.go`, `internal/wallet/report.go`)**:
   - Splits database capacity into main OLTP pool (`WALLET_DB_MAX_CONNS=10`) and a dedicated report pool (`WALLET_DB_REPORT_CONNS=2`) so heavy CSV statement or trial-balance exports cannot starve live transfers or gRPC calls.
4. **Query & Pool Instrumentation + Safe Profiling**:
   - `pg_stat_statements` enabled via `shared_preload_libraries=pg_stat_statements` and `02-extensions.sql` (`make slow-queries`).
   - `internal/platform/postgres/metrics.go` exports `pgxpool` connection counts/waits to Prometheus.
   - `internal/platform/debug/debug.go` exposes `/debug/pprof/` on internal ports (`wallet:9091`, `gateway:9088`) behind `mtls.Allow("ops")`.
5. **k6 Load Test Validation (`loadtest/transfers.js`)**:
   - Verified Episode 16 Compose stack under `grafana/k6:2.4.0` ramping up to `40 transfers/s` across `50` users (`GATEWAY_IP_LIMIT=1000`):
     - `2,774` transfers completed (`0.00%` failed), `med 8 ms`, `p95 39 ms`, `p99 92 ms`, `max 185 ms` — all thresholds (`p95<200ms`, `p99<500ms`, `checks>0.99`, `failed<0.01`) passed.
