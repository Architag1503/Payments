# Episode 22 — Performance Optimization

1. **What was implemented**: Added `internal/gateway/proxy_test.go` + `sync.Pool` 32 KiB `BufferPool` in `internal/gateway/proxy.go`, `000010_entries_by_time` covering index (`CREATE INDEX CONCURRENTLY`), `WALLET_DB_REPORT_CONNS` bulkhead pool for reports (`internal/wallet/report.go`), `internal/platform/postgres/metrics.go`, `internal/platform/debug/debug.go` (`/debug/pprof/` behind `mtls.Allow("ops")`), `deploy/postgres/02-extensions.sql` (`pg_stat_statements`), and `loadtest/{history,statement,sagas}.sql` + `month-end.sh`.
2. **Why the feature is required**: Prevents heavy month-end CSV reporting from starving real-time transfers, enables non-blocking index creation, exposes live CPU/heap profiling securely, and reduces proxy buffer allocations.
3. **Architecture & design decisions**:
   - `CREATE INDEX CONCURRENTLY` avoids table write locks during index builds and includes `(direction, amount)` for index-only scans.
   - `DBReportConns` isolates slow analytical queries onto a separate `pgxpool` of max 2 connections.
4. **Important files**:
   - `db/wallet/migrations/000010_entries_by_time.up.sql`, `deploy/postgres/02-extensions.sql`
   - `internal/gateway/{proxy,proxy_test}.go`, `internal/platform/debug/debug.go`, `internal/platform/postgres/metrics.go`
   - `internal/wallet/{report,statement_test,store}.go`, `loadtest/*.sql`
5. **Important Go concepts**: `sync.Pool` (`httputil.BufferPool`), `net/http/pprof` behind mTLS, `pgxpool.Stat` Prometheus collector.
6. **Commands executed**:
   - `git merge --ff-only origin/ep22`, `go mod download`, recreated `postgres` with `shared_preload_libraries=pg_stat_statements`, applied `02-extensions.sql`, migrated `wallet` to v10 as `wallet_owner`, `go vet ./...`, `make test`, `go test -bench=BenchmarkProxy -benchmem -count=3 ./internal/gateway/...`, `go test -race -count=1 -v ./internal/wallet/...`
7. **Tests performed**: `BenchmarkProxy-16` (`~255–322 µs/op`, `~18.0 KB/op`, `130 allocs/op`), `TestStatementPages` (`1,001` identical-timestamp deposits verified in order), `pg_stat_statements` active (`11` tracked queries), and all wallet `-race` tests passed.
8. **Common errors & solutions**: `CREATE INDEX CONCURRENTLY` cannot run inside a SQL transaction block (`000010` holds only that single statement).
9. **Relevant interview questions**: Why put `INCLUDE (direction, amount)` on `entries_account_id_created_at_idx`? Why isolate reporting queries into a separate `pgxpool` bulkhead?
10. **Git commit hash**: `f79c4c6` (`f79c4c64da10250d9572eeb62b405f7a2d79f166`)
