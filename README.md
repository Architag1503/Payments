# Payments Backend in Go (Microservices)

Production-grade, 6-microservice payments backend built in Go across the 24-episode **Build a Production-Grade Payments Backend with Go Microservices** course ([upstream course repository](https://github.com/dev-marker/payments)), preserved with full chronological episode-by-episode Git history, architecture guides, and production fixes.

## Development History (Episodes 01–24)

The `main` branch preserves the complete chronological progression from Episode 01 through Episode 24 (including the Episode 23 Helm single-pod `pre-install`/`pre-upgrade` migration Job fix, `.env.example` template, and architecture/episode documentation).

The Go module is named `github.com/fiston-user/payments` as built in the course so all imports, protobuf stubs, and `sqlc` packages build directly from clone.

| Episode | Topic | What is built |
|---|---|---|
| 01 | Build a Production-Grade Payments Backend | Project setup (`go.mod`), `cmd/wallet` skeleton, and local Docker Compose infra |
| 02 | Designing a Double-Entry Ledger | Double-entry ledger schema (`accounts`, `transactions`, `entries`, `account_balances`) and migrations |
| 03 | Type-Safe SQL with `sqlc` + `pgx` | `sqlc` queries, `pgx` connection pool, and `wallet.Store` |
| 04 | Config, Logging & Errors | Env config loader, `log/slog`, request IDs, HTTP middleware, and domain errors |
| 05 | The Wallet API | Wallet creation, deposits, validation, and keyset cursor pagination |
| 06 | Moving Money Safely | Concurrency-safe transfers with sorted `FOR UPDATE` row locks and serialization retries |
| 07 | Idempotency Keys | PostgreSQL `idempotency_keys` with request fingerprinting and Redis cache fast path |
| 08 | The Auth Service | `cmd/auth` with Argon2id passwords, EdDSA (Ed25519) JWT access tokens, and rotating refresh tokens |
| 09 | gRPC Between Services | Protobuf/Buf contracts, gRPC wallet server, interceptors, error mapping, and deadline-aware client |
| 10 | The API Gateway | `cmd/gateway` with JWT validation at the edge, Redis Lua rate limiting, CORS, timeouts, and user-owned wallets |
| 11 | Events with NATS JetStream | Transactional `outbox` table, polling `outbox.Relay`, NATS JetStream `WALLET` stream, and `cmd/eventlog` |
| 12 | Transfer Service & Sagas | `cmd/transfer` saga orchestrator (`pending` -> `funds_held` -> `completed` / compensation) with wallet holds |
| 13 | Notification Service | `cmd/notification` idempotent consumer, backoff retries, SMTP via Mailpit, and PostgreSQL DLQ + replay |
| 14 | Observability | OpenTelemetry tracing across HTTP, gRPC, and NATS (Jaeger), Prometheus metrics, and Grafana dashboards |
| 15 | Testing Like a Pro | Testcontainers integration suites, table tests, ledger invariants, race/fuzz fixes, and `k6` load test |
| 16 | Shipping It | Multi-stage Distroless `Dockerfile`, `/healthz`/`/readyz` probes with draining, embedded migrations, CI, and full Compose |
| 17 | Outbound Webhooks | `cmd/webhook` HMAC-SHA256 signed webhook deliveries, SSRF-safe dialer, retries, replay, and `cmd/webhook-receiver` |
| 18 | Multi-currency & FX | Expiring FX quotes, fixed-point rational math, 4-entry FX postings, and platform fees |
| 19 | Fraud & Risk Checks | Redis sliding-window velocity limits (`velocity.lua`), risk rules engine, and manual review queue |
| 20 | Reconciliation & Reporting | Advisory-lock leader election, nightly ledger reconciliation, and CSV statements / trial balances |
| 21 | Security Hardening | Service-to-service mTLS (`cmd/devca`), least-privilege Postgres roles (`*_owner`/`*_app`), RBAC, `audit_log`, and `govulncheck` |
| 22 | Performance | Realistic `k6` load test, mTLS `pprof`, reverse-proxy buffer pool, covering statement index (`CONCURRENTLY`), and report DB bulkhead |
| 23 | Kubernetes & Helm | `kind` cluster manifests, unified Helm chart (`deploy/helm/payments`), autoscaling/PDBs, and single-pod `pre-install`/`pre-upgrade` migration Jobs |
| 24 | Chaos & Final Verification | `cmd/chaos` game-day load & invariant verifier, Toxiproxy fault injection, `.env.example`, and complete docs |

## System Architecture

Six Go services in one module, each owning a dedicated PostgreSQL 17 database, communicating over HTTP, mTLS gRPC, and NATS JetStream:

| Service | Ports | Responsibility |
|---|---|---|
| `gateway` | `8080` (internal `9080`, mTLS debug `9088`) | Public edge entry point: EdDSA JWT checks, Redis rate limits, security headers, routing |
| `wallet` | `8081`, gRPC `9081`, internal `9091` | Double-entry ledger, holds, idempotency, FX conversion, reconciliation, CSV reports |
| `auth` | `8082`, internal `9082` | Users, Argon2id passwords, EdDSA access tokens, rotating refresh tokens, RBAC |
| `transfer` | `8083`, internal `9083` | Transfer sagas: hold, risk screening, capture/release, retries, compensation, audit log |
| `notification` | `8084` | Email notifications from NATS events, idempotent consumer, PostgreSQL DLQ |
| `webhook` | `8085` | HMAC-signed outbound webhook deliveries with retries, delivery log, and replay |

Infrastructure (Docker Compose): PostgreSQL 17, Redis 8, NATS JetStream, Mailpit, Jaeger, Prometheus, Grafana, and Toxiproxy (`chaos` profile).

Core financial invariants:
- Monetary amounts are always `int64` minor units (never floats).
- Balances are derived from `entries`; deferred triggers verify debits equal credits per currency on every transaction.
- Money-moving writes enforce idempotency and publish events via transactional `outbox` tables.

## Documentation

Comprehensive architecture guides and per-episode study notes live in [`docs/`](docs/00-Project-Overview.md):
- [Project Overview](docs/00-Project-Overview.md) · [Architecture](docs/01-Architecture.md) · [Tech Stack](docs/02-Technology-Stack.md) · [Environment Setup](docs/03-Environment-Setup.md)
- [Database Design](docs/04-Database-Design.md) · [API Docs](docs/05-API-Documentation.md) · [gRPC](docs/06-gRPC-Communication.md) · [Events](docs/07-Event-Driven-Architecture.md) · [Sagas](docs/08-Saga-Pattern.md)
- [Testing](docs/09-Testing-Strategy.md) · [Observability](docs/10-Observability.md) · [Docker & CI/CD](docs/11-Docker-and-CI-CD.md) · [Kubernetes & Helm](docs/12-Kubernetes-and-Helm.md)
- [Security](docs/13-Security.md) · [Performance](docs/14-Performance.md) · [Chaos Engineering](docs/15-Chaos-Engineering.md) · [Troubleshooting](docs/16-Troubleshooting.md)
- Episode Notes: [`docs/episodes/episode-01.md`](docs/episodes/episode-01.md) through [`docs/episodes/episode-24.md`](docs/episodes/episode-24.md)

## Quick Start

Prerequisites: Go 1.26+, Docker & Docker Compose, and GNU `make` (`sqlc`, `buf`, `migrate`, `kind`, `kubectl`, `helm` for codegen/K8s).

```bash
git clone https://github.com/Architag1503/Payments.git
cd Payments

cp .env.example .env                              # local host-side env overrides (never committed)
make keys                                         # dev Ed25519 signing keys in gitignored secrets/
make certs                                        # dev CA + mTLS certs in gitignored secrets/tls/
docker compose --profile app up -d --build --wait # infrastructure, migrations, and all six services
```

Send requests using the `.http` scenarios in [`api/`](api) (starting with [`api/gateway.http`](api/gateway.http)) or open local UIs:

| UI | URL |
|---|---|
| Mailpit (emails) | http://localhost:8025 |
| Jaeger (traces) | http://localhost:16686 |
| Prometheus | http://localhost:9090 |
| Grafana | http://localhost:3000 |

## Tests & Validation

```bash
make test             # fast unit tests (-short)
make test-integration # full test suite against real Postgres, Redis & NATS via Testcontainers
make test-race        # full suite with Go race detector (CI)
make loadtest         # k6 transfer load test against running Compose stack
helm lint deploy/helm/payments -f deploy/helm/payments/values-kind.yaml --set image.tag=dev
```

## License

[MIT](LICENSE) (upstream course code `Copyright (c) 2026 dev-marker`). This repository is educational/reference code; treat it as a starting point rather than a drop-in production system for real money.
