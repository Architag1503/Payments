# Episode 17 — Outbound Webhooks

1. **What was implemented**: Added the 6th microservice `webhook` (`cmd/webhook`, `db/webhook`, `internal/webhook`), HMAC-SHA256 signature & replay-window verification (`internal/webhook/signature`), SSRF-resistant HTTP client (`client.go`), NATS `TRANSFER` fanout (`fanout.go`), backoff retry worker (`worker.go`), delivery log/replay API (`api.go`, `deliveries.go`), `cmd/webhook-receiver`, and `api/webhooks.http`.
2. **Why the feature is required**: Merchants need real-time asynchronous notifications when transfers complete or fail, protected by cryptographic payload verification and SSRF safeguards.
3. **Architecture & design decisions**:
   - `client.go` checks URL scheme/user/IP before resolving AND validates resolved IP addresses inside `net.Dialer.Control` (`169.254.169.254` always blocked; loopback/private blocked in production; redirects disabled via `http.ErrUseLastResponse`) to defeat DNS rebinding.
   - `signature.Verify` enforces `HMAC-SHA256` over `<timestamp>.<body>` with `hmac.Equal` and timestamp freshness window.
   - `worker` runs scheduled retries (`next_attempt_at`) with jitter and logs every attempt for manual replay.
4. **Important files**:
   - `cmd/webhook/{main,config}.go`, `cmd/webhook-receiver/main.go`, `db/webhook/migrations/000001_webhooks.up.sql`
   - `internal/webhook/{api,client,deliveries,fanout,worker,worker_test}.go` & `signature/signature.go`
5. **Important Go concepts**: `net.Dialer.Control` syscall hook for post-DNS SSRF blocking, `crypto/hmac` + `subtle`/constant-time verification, `http.ErrUseLastResponse`.
6. **Commands executed**:
   - `git merge --ff-only origin/ep17`, created `webhook` DB, `make SERVICE=webhook migrate-up`, `go vet ./...`, `make test`, `go test -race -count=1 -v ./internal/webhook/...`
7. **Tests performed**: `TestVerify` (6 signature/tamper/replay subtests) and `TestWorker` (`fails_twice,_then_works` & `never_works` on Postgres Testcontainer) passed under `-race`.
8. **Common errors & solutions**: `webhook` DB had to be created on running `payments-postgres` because `01-create-databases.sql` only auto-runs on initial volume creation.
9. **Relevant interview questions**: Why isn't checking `url.Hostname()` before `http.Get()` sufficient against SSRF? Why sign `timestamp + "." + body` instead of just `body`?
10. **Git commit hash**: `525b95c` (`525b95c4998f30a7ed98bf1a061abbf12b3bc236`)
