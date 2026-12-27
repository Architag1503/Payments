# Episode 15 — Integration Testing and Load Testing

1. **What was implemented**: Built `internal/platform/testkit` using `testcontainers-go` (Postgres with migrations, Redis, NATS), added `TestMain` across integration packages (`-short` skips containers for fast `make test`), added `TestBooksBalanceUnderLoad`, `FuzzDecodeCursor` regression corpus, `internal/notification/cache.go` + `cache_test.go`, `internal/transfer/http_test.go`, `Makefile test-integration` / `test-race` / `loadtest`, and `loadtest/transfers.js` (`k6`).
2. **Why the feature is required**: Eliminates shared test database pollution between tests, enables hermetic CI integration testing with `-race`, and benchmarks end-to-end throughput/latency with `k6`.
3. **Architecture & design decisions**: Each test package starts one container set per package in `TestMain` (`-p 4` parallelism in Makefile avoids starting too many Docker containers simultaneously), with `t.Parallel()` tests inside each package using unique UUIDs or temporary tables.
4. **Important files**:
   - `internal/platform/testkit/testkit.go`
   - `internal/*/main_test.go`, `internal/wallet/books_test.go`, `internal/wallet/cursor_test.go`, `internal/transfer/http_test.go`
   - `loadtest/transfers.js`
5. **Important Go concepts**: `TestMain(m *testing.M)`, `testing.Short()`, Go fuzzing (`func FuzzDecodeCursor(f *testing.F)`), `-race` detector synchronization fixes.
6. **Commands executed**:
   - `git merge --ff-only origin/ep15`, `go mod download`
   - `go vet ./...`, `make test` (short unit suite)
   - `make test-race TESTFLAGS="-v"` (using 64-bit UCRT64 `gcc 16.2.0` outside sandbox for Testcontainers Docker pipe)
7. **Tests performed**: Both `make test` (unit) and `make test-race` (all 7 Testcontainers packages + race detector) passed cleanly (`TestBooksBalanceUnderLoad`: `164` succeeded, `136` insufficient funds, books balanced; `FuzzDecodeCursor`: 4 seeds passed).
8. **Common errors & solutions**:
   - Legacy 32-bit `C:\MinGW\bin\gcc.exe` failed CGO `-race` builds with `{Illegal System DLL Relocation}`; solved by placing 64-bit `C:\msys64\ucrt64\bin` (`gcc 16.2.0`) first on `PATH`.
   - Testcontainers requires `//./pipe/docker_engine` access (`BypassSandbox: true` on Windows sandbox).
9. **Relevant interview questions**: How does `testkit.Main` balance Testcontainers startup cost vs test isolation? What kinds of concurrency bugs did `-race` catch?
10. **Git commit hash**: `5719d70` (`5719d703abba739dac2d90c87f95a440f17ad22a`)
