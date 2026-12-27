# 09 — Testing Strategy

## Test Layers
1. **Fast Unit Tests (`make test` / `go test -short -count=1 ./...`)**:
   - Runs in ~1–3s with zero Docker dependencies.
   - Covers `internal/fx` exact decimal/big.Int math (`TestParseRate`, `TestConvert`, `TestCost`, `TestFee`), `internal/auth` Argon2id & JWT negative cases (`alg: none`, `HS256` key-confusion, wrong audience), `internal/transfer` state machine (`TestTransitions`) and risk rule engine (`TestEngine`), `internal/gateway` RPC error mapping (`TestFromRPC`), `internal/webhook/signature` HMAC verification & replay window (`TestVerify`), `internal/platform/{config,httpx,health,postgres}` and `FuzzDecodeCursor`.
2. **Testcontainers Integration Tests (`make test-integration` / `go test -count=1 -p 4 ./...`)**:
   - `internal/platform/testkit` launches real `postgres:17-alpine` (with all service migrations applied), `redis:8-alpine`, and `nats:2.11-alpine` containers per test package in `TestMain`, cleaning up automatically via `ryuk`.
   - Verifies ledger invariants under concurrent load (`TestBooksBalanceUnderLoad`, `TestConcurrentTransfersConserveMoney`), `TestRuntimeRole` least-privilege SQL enforcement, `TestReconcileFindsTampering`, `TestStatementPages`, `TestRetry` & `TestTransferRetryStorm`, `TestOneLeader`, `TestRelay` NATS dedup, `TestConsume` DLQ & replay, `TestWorker` webhook retries, `TestReviewAudited`, and `TestAllow` mTLS rejection.
3. **Go Race Detector (`make test-race` / `go test -race -count=1 -p 4 ./...`)**:
   - Runs the entire unit + Testcontainers suite with `-race` (requires 64-bit `gcc` on Windows, e.g. MSYS2 UCRT64).
4. **Static Analysis & Security Scans**:
   - `go vet ./...`, `go tool staticcheck ./...`, `buf lint`, `go tool govulncheck ./...`.
5. **Load & Chaos Testing**:
   - `loadtest/transfers.js` (`grafana/k6:2.4.0` ramping up to 40 transfers/sec across 50 users).
   - `cmd/chaos` + `chaos/gameday.sh` (Toxiproxy + container kills/restarts + automated ledger consistency scoreboard).
