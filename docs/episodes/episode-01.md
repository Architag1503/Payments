# Episode 01 — Initial Project and Infrastructure

1. **What was implemented**: Bootstrapped the `github.com/fiston-user/payments` Go module, added `cmd/wallet/main.go` with an HTTP `/healthz` handler and graceful OS signal shutdown, and created `docker-compose.yml` defining `postgres:17-alpine`, `redis:8-alpine`, and `nats:2.11-alpine` (with JetStream `-js -m 8222`).
2. **Why the feature is required**: Establishes the reproducible local infrastructure dependencies and clean startup/shutdown lifecycle before adding stateful business logic.
3. **Architecture & design decisions**: Uses Go's stdlib `net/http` `ServeMux` routing (`"GET /healthz"`), `ReadHeaderTimeout: 5s` slowloris protection, and `signal.NotifyContext` with a `10s` `srv.Shutdown` deadline.
4. **Important files**:
   - `go.mod` — Module definition (`github.com/fiston-user/payments`).
   - `cmd/wallet/main.go` — HTTP server, `/healthz`, graceful shutdown.
   - `docker-compose.yml` — Postgres, Redis, and NATS JetStream containers.
5. **Important Go concepts**: `context.Context` cancellation via `signal.NotifyContext`, `log/slog` structured handler, goroutine server execution with `http.ErrServerClosed` filtering.
6. **Commands executed**:
   - `git switch -c learning/episode-wise origin/ep01`
   - `docker compose up -d --wait`
   - `go vet ./...`, `go build ./cmd/wallet`
   - `Invoke-RestMethod http://localhost:8081/healthz`
7. **Tests performed**: Verified `postgres`, `redis`, and `nats` health (`pg_isready`, `redis-cli ping -> PONG`, `http://localhost:8222/jsz`); verified `wallet` returned `{"status":"ok"}` on `:8081/healthz`. (No Go `*_test.go` files exist in Ep 01.)
8. **Common errors & solutions**: Pre-existing `A:\payments` containers occupied ports `5432`/`6379`/`4222`/`8222`; removed old containers and `payments_pgdata` volume with user approval before bringing up fresh infra.
9. **Relevant interview questions**: Why does `http.Server` require `ReadHeaderTimeout`? How do `signal.NotifyContext` and `srv.Shutdown(ctx)` ensure zero dropped in-flight requests?
10. **Git commit hash**: `e72c8be` (`e72c8bea942d6387911f57f80ae25ebcbbe52c49`)
