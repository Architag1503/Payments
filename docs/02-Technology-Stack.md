# 02 — Technology Stack

## Language & Runtime
- **Go**: `go 1.26.11` in `go.mod` (verified locally with `go1.27.5 windows/amd64`).
- **Standard library first**: `net/http` (`ServeMux` method+path routing), `log/slog`, `crypto/ed25519`, `crypto/tls`, `math/big`, `embed`, `sync.Pool`, `net/http/httputil.ReverseProxy`.

## Data & Messaging Infrastructure
| Component | Version (Compose / Kind) | Usage |
|---|---|---|
| **PostgreSQL** | `postgres:17-alpine` | Primary transactional store (5 isolated DBs), double-entry triggers, `pg_stat_statements`, advisory locks for leader election |
| **Redis** | `redis:8-alpine` | Idempotency fast-path cache (`SET NX EX`), Lua token-bucket rate limiter (`ratelimit.lua`), sliding-window risk velocity counters (`velocity.lua`) |
| **NATS + JetStream** | `nats:2.11-alpine` (`-js -m 8222`) | Durable event streams (`WALLET`, `TRANSFER`), deduplication via `Nats-Msg-Id`, pull/push durable consumers |
| **Mailpit** | `axllent/mailpit:v1.27` | Local SMTP capture (`:1025`) and inbox UI/API (`:8025`) |

## Key Go Libraries (`go.mod`)
- **Database & Migrations**: `github.com/jackc/pgx/v5 v5.13.0`, `github.com/golang-migrate/migrate/v4 v4.20.1` (`pgx/v5` + `iofs` embedded migrations).
- **gRPC & Protobuf**: `google.golang.org/grpc v1.85.0`, `google.golang.org/protobuf v1.36.12`.
- **Auth & Security**: `golang.org/x/crypto v0.59.0` (`argon2.IDKey`), `github.com/golang-jwt/jwt/v5 v5.3.1` (`EdDSA`), `golang.org/x/vuln` (`govulncheck` Go tool).
- **Messaging & Cache**: `github.com/nats-io/nats.go v1.55.0`, `github.com/redis/go-redis/v9 v9.23.0`.
- **Observability**: `go.opentelemetry.io/otel v1.47.0`, `otlptracehttp`, `otelhttp`, `otelgrpc`, `github.com/prometheus/client_golang v1.25.0`.
- **Testing & Linting**: `github.com/testcontainers/testcontainers-go v0.45.0` (postgres, redis, nats), `honnef.co/go/tools` (`staticcheck`), `golang.org/x/perf/cmd/benchstat`.

## Observability, Container, Testing & Orchestration Tooling
- **Observability**: `jaegertracing/jaeger:2.22.0` (OTLP `:4317/:4318`, UI `:16686`), `prom/prometheus:v3.15.1` (`:9090`), `grafana/grafana:13.2.6` (`:3000`).
- **Containers & Chaos**: Docker / Docker Compose (`Dockerfile` multi-stage `golang:1.26.11-alpine` -> `gcr.io/distroless/static-debian12:nonroot`), `ghcr.io/shopify/toxiproxy:2.12.0` (`:8474`).
- **Codegen**: `sqlc` (`v1.32.0` verified), `buf` (`1.76.0` verified) + `protoc-gen-go` + `protoc-gen-go-grpc`.
- **Load & K8s**: `grafana/k6:2.4.0`, `kind` (`v0.33.0`), `kubectl` (`v1.36.1`), `helm` (`v4.3.3`).
