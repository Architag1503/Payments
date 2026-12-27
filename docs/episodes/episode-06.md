# Episode 06 — Safe Money Transfers

1. **What was implemented**: Added `POST /v1/transfers` (`internal/wallet/transfer.go`, `service.go`, `http.go`), `FOR UPDATE` row locking ordered deterministically by UUID, insufficient-funds checks, `internal/platform/postgres/retry.go` handling PostgreSQL serialization (`40001`) and deadlock (`40P01`) retries with jittered backoff, and concurrency stress tests (`transfer_test.go`).
2. **Why the feature is required**: Concurrent transfers between the same pair of wallets (e.g., A->B and B->A) would otherwise deadlock or permit double-spending / negative balances under read-committed isolation.
3. **Architecture & design decisions**: Always lock participating accounts in sorted `uuid.UUID` byte order (`FOR UPDATE`) inside the transaction before reading derived balances, and retry transient SQLSTATE `40001`/`40P01` errors via `postgres.Retry`.
4. **Important files**:
   - `internal/platform/postgres/retry.go` & `retry_test.go`
   - `internal/wallet/transfer.go` & `transfer_test.go`
   - `db/wallet/queries/accounts.sql` (locked balance query)
5. **Important Go concepts**: `bytes.Compare` UUID lock ordering, `math/rand/v2` jittered exponential backoff, `errors.As` matching PostgreSQL error codes, `sync.WaitGroup` concurrency tests.
6. **Commands executed**:
   - `git merge --ff-only origin/ep06`
   - `go vet ./...`, `make test TESTFLAGS="-v"`
7. **Tests performed**: `TestRetry` (5 subtests), `TestTransferEndpoint` (7 subtests), `TestTransferCannotOverdraw`, and `TestConcurrentTransfersConserveMoney` (`166` succeeded, `34` refused for insufficient funds, total money strictly conserved) all passed.
8. **Common errors & solutions**: Without deterministic lock ordering, bidirectional transfers deadlock on row locks; sorting IDs eliminates lock cycles entirely.
9. **Relevant interview questions**: How does lock ordering prevent deadlocks? Why does `postgres.Retry` still handle `40001`/`40P01` even with ordered locks?
10. **Git commit hash**: `99d60ba` (`99d60ba450aac43adee32e1a67c8b8cbf902c1b7`)
