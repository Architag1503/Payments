# Episode 12 — Transfer Service and Sagas

1. **What was implemented**: Created the `transfer` microservice (`cmd/transfer`, `db/transfer` migrations `000001_transfers` & `000002_outbox`), added wallet `holds` (`000005_holds`) and gRPC `Hold`/`Capture`/`Release` RPCs, implemented the orchestrated transfer saga (`internal/transfer/saga.go`, `state.go`, `store.go`), and updated `gateway` to route `/v1/transfers` to `transfer`.
2. **Why the feature is required**: Separates cross-wallet transfer orchestration, retries, and compensation from the core ledger service so long-running or partially failing transfers never leave funds stuck or lost.
3. **Architecture & design decisions**:
   - `POST /v1/transfers` returns `202 Accepted` asynchronously after persisting the transfer.
   - Wallet `Hold` isolates reserved funds in a dedicated `holds` table and posts ledger hold entries.
   - Saga state machine validates transitions (`pending -> funds_held -> completed` or `compensating -> reversed` / `failed`), retries transient wallet failures, compensates via `Release` on permanent receiver failure, and resumes unfinished sagas on startup.
4. **Important files**:
   - `cmd/transfer/{main,config}.go`, `db/transfer/migrations/*`, `db/wallet/migrations/000005_holds.up.sql`
   - `internal/transfer/{saga,state,store,transfer,wallet,http,saga_test,state_test}.go`
   - `internal/wallet/holds.go`, `grpc.go`
5. **Important Go concepts**: Explicit finite-state-machine transition map, background recovery loop resuming in-flight sagas from Postgres, compensating transaction design.
6. **Commands executed**:
   - `git merge --ff-only origin/ep12`, `make migrate-up` (wallet v5), `make SERVICE=transfer migrate-up` (transfer v2), `buf lint`, `go vet ./...`, `make test REDIS_TEST_URL="redis://localhost:6380/1" TESTFLAGS="-v"`
7. **Tests performed**: `TestTransitions` (10 transitions), `TestSaga` (`completes`, `insufficient_funds`, `receiver_frozen`, `wallet_down_for_a_while`), and `TestSagaResumesAfterCrash` all passed.
8. **Common errors & solutions**: None.
9. **Relevant interview questions**: Why return `202 Accepted` with a `Location` header for saga transfers? What happens if `transfer` crashes right after `wallet.Hold` succeeds?
10. **Git commit hash**: `b2c5365` (`b2c53657e665c442bb4bd5a4b8e1d97bd65c68eb`)
