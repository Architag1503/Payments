# 03 — Environment Setup

## Prerequisites (Verified Local Versions)
- **Git**: `2.45.2.windows.1`
- **Go**: `go1.27.5 windows/amd64` (module targets `go 1.26.11`)
- **Docker & Docker Compose**: Docker `29.10.1`, Compose `v5.8.1`
- **GNU Make**: `4.4.1` (`ezwinports.make` on Windows; avoid legacy 32-bit GnuWin32 `make.exe`)
- **CGO / Race Detector on Windows**: 64-bit MSYS2 UCRT64 `gcc` (`16.2.0` in `C:\msys64\ucrt64\bin`) placed before legacy 32-bit `C:\MinGW\bin` on `PATH`
- **Optional / Codegen & K8s**: `sqlc v1.32.0`, `migrate`, `buf 1.76.0`, `grpcurl`, `openssl 3.2.1`, `kind v0.33.0`, `kubectl v1.36.1`, `helm v4.3.3`

## Initial Setup Steps

```bash
# 1. Generate local Ed25519 JWT signing keys (stored in gitignored secrets/)
make keys

# 2. Generate local development CA and service mTLS certificates (stored in secrets/tls/)
make certs

# 3. Copy environment template (never commit .env)
cp .env.example .env
```

On Windows without `openssl` directly on PowerShell `PATH`, use Git for Windows' `C:\Program Files\Git\usr\bin\openssl.exe` for `make keys`.

## Starting Infrastructure & Microservices
```bash
# Infrastructure only (PostgreSQL, Redis, NATS, Mailpit, Jaeger, Prometheus, Grafana)
docker compose up -d --wait

# Complete stack (infrastructure + embedded migrations + all 6 Distroless services)
docker compose --profile app up -d --build --wait
```

## Windows Local Redis Port Note
If the host runs a legacy Windows `Redis` service (`v3.0.504`) on port `6379`, host-side tests (`REDIS_TEST_URL`) and binaries dialing `localhost:6379` will hit Redis 3.0 instead of Docker Redis 8 (`8.12.2`), causing Lua `HSET` multi-field calls in `internal/gateway/ratelimit.lua` to fail.
- This workspace uses a gitignored `docker-compose.override.yml` with `!override` mapping `payments-redis` to `127.0.0.1:6380:6379` for host-side runs while containerized services keep using `redis://redis:6379/0` on the Docker network.

## Environment Variables Reference
See [`.env.example`](../.env.example) for the complete list of documented environment variables across `gateway`, `wallet`, `auth`, `transfer`, `notification`, `webhook`, OpenTelemetry, and test suites.
