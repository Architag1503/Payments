# Episode 03 — Type-Safe SQL with sqlc and pgx

1. **What was implemented**: Added `sqlc.yaml` and SQL queries (`accounts.sql`, `ledger.sql`), generated `internal/wallet/walletdb`, implemented `internal/platform/postgres/postgres.go` (`pgxpool`), domain types (`internal/wallet/ledger.go`), transactional `Store` (`internal/wallet/store.go`), integration tests (`store_test.go`), and `/readyz` database readiness ping.
2. **Why the feature is required**: Eliminates runtime SQL typos and reflection overhead while managing connection pooling and atomic database transactions cleanly.
3. **Architecture & design decisions**: `Store.PostTransaction` validates non-empty postings and matching currency in Go before wrapping transaction + entry inserts inside `pgx.BeginTxFunc`, ensuring automatic rollback on constraint failure.
4. **Important files**:
   - `sqlc.yaml` & `db/wallet/queries/*.sql` — Type-safe query definitions with `pgx/v5` and `uuid.UUID` overrides.
   - `internal/platform/postgres/postgres.go` — `pgxpool.NewWithConfig` wrapper.
   - `internal/wallet/store.go`, `ledger.go`, `store_test.go` — Repository and integration tests.
   - `internal/wallet/walletdb/*.go` — `sqlc` generated bindings.
5. **Important Go concepts**: `pgxpool.Pool`, `sqlc` interface `DBTX` accepting either pool or `pgx.Tx`, `errors.As` inspecting `*pgconn.PgError` (`23514` check violation).
6. **Commands executed**:
   - `git merge --ff-only origin/ep03`
   - `go mod download`, `sqlc generate` (verified clean generation, restored original generated header)
   - `go vet ./...`, `make test TESTFLAGS="-v"`, built & tested `cmd/wallet` `/healthz` and `/readyz`
7. **Tests performed**: `TestPostTransaction`, `TestPostTransactionRejectsUnbalanced`, `TestAccountNotFound` all passed against PostgreSQL 17; live `wallet` `/readyz` returned `{"status":"ready"}`.
8. **Common errors & solutions**: `sqlc v1.32.0` emits slightly newer header comments than `v1.31.1` in `walletdb`; verified generation works and kept upstream files clean.
9. **Relevant interview questions**: How does `sqlc` differ from an ORM like GORM? How does `pgxpool` manage connection lifecycle and `Ping` readiness checks?
10. **Git commit hash**: `3a0159f` (`3a0159fbf708606025d90271500e25a527e1f265`)
