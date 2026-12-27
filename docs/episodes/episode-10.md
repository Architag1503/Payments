# Episode 10 — API Gateway

1. **What was implemented**: Built the `gateway` service (`cmd/gateway`, `internal/gateway`) with edge JWT authentication, atomic Redis Lua token-bucket rate limiting (`ratelimit.lua`), CORS allowlist (`cors.go`), per-route request timeouts, body size limit (`64 KiB`), security headers, gRPC-to-HTTP error translation (`errors.go`), reverse proxy (`proxy.go`), user ownership checks on wallets, and `api/gateway.http`.
2. **Why the feature is required**: Consolidates cross-cutting edge concerns (JWT checks, rate limits, timeouts, CORS) into one internet-facing boundary while keeping internal services isolated and asserting wallet ownership from JWT `sub`.
3. **Architecture & design decisions**:
   - Public routes (`/v1/auth/{register,login,refresh}`) apply per-IP rate limits; private routes verify JWT first, then apply per-user rate limits.
   - `ratelimit.lua` executes atomically on Redis (`EVALSHA`) using Redis's `TIME` clock so all gateway replicas share consistent token buckets; fails open with warning log if Redis is unreachable.
   - Wallets now infer `owner_id` from verified JWT claims and enforce ownership on reads, deposits, and transfers.
4. **Important files**:
   - `cmd/gateway/{main,config}.go`
   - `internal/gateway/{gateway,proxy,ratelimit,cors,errors,wallet}.go` & `ratelimit.lua`
   - `internal/gateway/{gateway_test,ratelimit_test,errors_test}.go`
5. **Important Go concepts**: `//go:embed ratelimit.lua`, `httputil.ReverseProxy`, `http.MaxBytesReader`, `context.WithTimeout` middleware.
6. **Commands executed**:
   - `git merge --ff-only origin/ep10`, `go vet ./...`, `make test REDIS_TEST_URL="redis://localhost:6380/1" TESTFLAGS="-v"`
7. **Tests performed**: `TestLimiter`, `TestLimiterIsAtomic` (`10` of `50` concurrent requests allowed), `TestProxy`, `TestFromRPC`, plus updated `TestGRPCAuth` and `TestDeposit`/`TestTransferEndpoint` ownership rejection tests all passed.
8. **Common errors & solutions**: `TestLimiter` initially failed (`Wrong number of args calling Redis command From Lua script` on `HSET`) because a local Windows Redis `3.0.504` service intercepted `localhost:6379`; resolved via gitignored `docker-compose.override.yml` mapping Docker Redis `8.12.2` to `127.0.0.1:6380`.
9. **Relevant interview questions**: Why use a Redis Lua script with Redis's own `TIME` instead of Go `Get`/`Set` calls? Why fail open when the rate limiter Redis is down?
10. **Git commit hash**: `907908a` (`907908ad7b9e70b4d7d4b0824a112e46b3f51e78`)
