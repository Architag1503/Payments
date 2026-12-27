# Episode 07 — Idempotency Keys

1. **What was implemented**: Added `000003_idempotency_keys` migration, `internal/platform/idempotency` (request fingerprinting, Postgres claim/commit/cleanup, `ErrInProgress`, `ErrKeyReused`), `internal/platform/redis`, Redis fast-path caching (`cache.go`), `Idempotency-Key` enforcement on deposits and transfers, and concurrency retry-storm tests (`TestTransferRetryStorm`).
2. **Why the feature is required**: Network retries after timeouts must safely replay the exact original response instead of debiting a customer twice, while rejecting accidental reuse of a key for a different payload.
3. **Architecture & design decisions**:
   - PostgreSQL `idempotency_keys (scope, key)` is the source of truth: inserts `in_progress` atomically, executes business logic + ledger inserts inside the same `pgx.Tx`, and saves the response on commit (or deletes the row on error so failed requests don't burn keys).
   - Redis (`SET NX EX`) provides a fast non-authoritative cache path in front of Postgres, falling back gracefully when Redis is unavailable.
4. **Important files**:
   - `db/wallet/migrations/000003_idempotency_keys.up.sql`
   - `internal/platform/idempotency/{idempotency,store,cache,idempotency_test}.go`
   - `internal/platform/redis/redis.go`
5. **Important Go concepts**: SHA-256 canonical request fingerprinting, atomic transaction wrapping (`func(pgx.Tx) (Response, error)`), background key cleanup goroutine.
6. **Commands executed**:
   - `git merge --ff-only origin/ep07`
   - `go mod download`, `make migrate-up`, `go vet ./...`, `make test TESTFLAGS="-v"`
7. **Tests performed**: `TestRun` (7 subtests covering replay, key reuse conflict, failure non-burning, in-progress rejection) and `TestTransferRetryStorm` (`1` ran, `19` refused as in-progress) passed.
8. **Common errors & solutions**: None during Ep 07; Redis unavailability degrades cleanly to Postgres-only correctness.
9. **Relevant interview questions**: Why store idempotency state in the same database transaction as the ledger write? What happens when a retry arrives while the first request is still executing?
10. **Git commit hash**: `6f4e9c4` (`6f4e9c4ab08f81b0456c5be5f39379545246c50e`)
