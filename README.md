# Go Distributed Payments Backend

A six-service distributed payments platform built in Go (`1.26+`), backed by isolated PostgreSQL 17 databases, Redis 8, NATS JetStream, mTLS, OpenTelemetry, Docker Compose, and Helm/Kubernetes.

The system implements double-entry ledger accounting, idempotent money movement, saga-based transfers with holds and compensation, expiring FX conversions, velocity-based fraud screening, leader-elected reconciliation, signed outbound webhooks, and chaos-tested fault recovery.

---

## Architecture Overview

```text
                          External Clients
                                 │
                                 ▼
                   ┌───────────────────────────┐
                   │     gateway (:8080)       │
                   │  EdDSA JWT · Rate Limits  │
                   │  CORS · Security Headers  │
                   └─┬──────┬────────┬───────┬─┘
         HTTP proxy  │      │        │       │  gRPC (mTLS :9081)
      ┌──────────────┘      │        │       └─────────────────────┐
      ▼                     ▼        ▼                             ▼
┌───────────┐        ┌────────────┐ ┌───────────┐        ┌──────────────────┐
│   auth    │        │  transfer  │ │  webhook  │        │      wallet      │
│  (:8082)  │        │  (:8083)   │ │  (:8085)  │        │ (:8081 / :9081)  │
└─────┬─────┘        └─────┬──────┘ └─────┬─────┘        └────────┬─────────┘
      │                    │  gRPC mTLS   │                       │
      │                    └──────────────┼──────────────────────►│
      ▼                                   │                       ▼
 [auth DB]             [transfer DB]      │                 [wallet DB]
                       [Redis]            │                 [Redis]
                           │              │                       │
                           └──────┬───────┴─────────┬─────────────┘
                              Transactional Outbox  │  NATS JetStream
                                  │                 │  (WALLET, TRANSFER)
                                  ▼                 ▼
                           ┌──────────────────────────┐
                           │   notification (:8084)   │
                           │  DLQ · mTLS auth lookup  │
                           │  SMTP -> Mailpit (:1025) │
                           └────────────┬─────────────┘
                                        ▼
                                [notification DB]
```

### Core Engineering Guarantees

- **Strict Integer Double-Entry Ledger:** All monetary values are represented as `int64` minor units (never floating-point). Every `transactions` record creates balanced `debit` and `credit` rows in `entries`, enforced at `COMMIT` via `DEFERRABLE` PostgreSQL constraint triggers (`check_transaction_balanced`). Ledger tables are append-only via triggers (`forbid_ledger_changes`) and database role permissions, while balances are derived dynamically through `account_balances`.
- **Idempotency & Concurrency Safety:** Money-moving endpoints enforce SHA-256 request-fingerprint idempotency backed by PostgreSQL (`idempotency_keys`) and a Redis fast path. Direct ledger transfers lock accounts in sorted UUID order (`FOR UPDATE`) and retry serialization/deadlock errors (`40001`/`40P01`).
- **Saga Orchestration & Transactional Outbox:** Cross-service transfers coordinate `hold -> risk screening -> capture/release` steps over mTLS gRPC with durable saga state and compensation on failures. Domain events (`wallet.events.*`, `transfer.events.*`) are persisted atomically alongside business writes in `outbox` tables and relayed to NATS JetStream with deduplication IDs.
- **Zero-Trust Internal Networking & Least Privilege:** Internal HTTP/gRPC paths use mutual TLS (`internal/platform/mtls`) with SAN-based caller allowlists, Ed25519 JWT validation, and separate `<service>_owner` (migration-only) vs. `<service>_app` (runtime) PostgreSQL roles.
- **Safe Kubernetes Schema Rollouts:** Schema migrations run in single-pod Helm `pre-install`/`pre-upgrade` `Job`s (`deploy/helm/payments/templates/migrate-job.yaml`) rather than deployment `initContainers`, eliminating multi-replica `pg_advisory_lock` / `CREATE INDEX CONCURRENTLY` races and preventing HPA scale-outs from running migrations.

---

## Services & Supporting Binaries

| Component | Entrypoint | Ports | Responsibilities |
|---|---|---|---|
| **Gateway** | [`cmd/gateway`](cmd/gateway) | `8080`, internal `9080`, mTLS `9088` | Public API edge, EdDSA JWT checks, Redis Lua token-bucket rate limiting, timeouts, reverse proxy & gRPC translation |
| **Wallet** | [`cmd/wallet`](cmd/wallet) | `8081`, gRPC `9081`, internal `9091` | Double-entry ledger, deposits, holds/capture/release, idempotency, expiring FX quotes, leader-elected reconciliation, CSV reports, private payment assets (`/v1/assets`) |
| **Auth** | [`cmd/auth`](cmd/auth) | `8082`, internal `9082` | User registration/login, Argon2id hashing, Ed25519 JWT issuance, rotating refresh tokens with reuse detection, RBAC (`reviewer`) |
| **Transfer** | [`cmd/transfer`](cmd/transfer) | `8083`, internal `9083` | Transfer saga engine, Redis sliding-window velocity limits, risk rules engine, manual review workflow, immutable `audit_log` |
| **Notification** | [`cmd/notification`](cmd/notification) | `8084` | Idempotent NATS JetStream consumer, backoff retries, PostgreSQL dead-letter queue (`-replay-dead-letters`), SMTP delivery |
| **Webhook** | [`cmd/webhook`](cmd/webhook) | `8085` | Merchant endpoint registry, HMAC-SHA256 webhook signing, SSRF-safe HTTP dialer, exponential retry worker, manual replay |

Supporting tools under [`cmd/`](cmd):
- [`cmd/devca`](cmd/devca) — Development CA and per-service mTLS certificate generator (`secrets/tls/*`).
- [`cmd/eventlog`](cmd/eventlog) — Durable NATS JetStream inspector for `wallet.events.>`.
- [`cmd/webhook-receiver`](cmd/webhook-receiver) — Local merchant receiver verifying webhook signatures and deduplication headers.
- [`cmd/chaos`](cmd/chaos) — Concurrent load generator and 6-point post-chaos financial invariant verifier.

---

## Repository Structure

```text
.
├── api/                 # VS Code REST Client scenarios (gateway, transfers, fx, risk, reports, webhooks)
├── chaos/               # Chaos Game Day fault injection script (gameday.sh) and saga inspection SQL
├── cmd/                 # Service entrypoints, config loaders, and operational CLI binaries
├── db/                  # Embedded migrations loader (migrations.go), SQL migrations, and sqlc queries
├── deploy/
│   ├── chaos/           # Toxiproxy configuration for gRPC/HTTP fault injection
│   ├── grafana/         # Provisioned datasources and Payments dashboard JSON
│   ├── helm/payments/   # Unified Helm chart (Deployments, pre-upgrade migration Jobs, HPA, PDB, Services)
│   ├── kind/            # 3-node kind cluster config and in-cluster Postgres/Redis/NATS/Mailpit + NetworkPolicy
│   ├── postgres/        # Init scripts for least-privilege roles, databases, and pg_stat_statements
│   └── prometheus/      # Scrape configuration across all services
├── docs/                # Architecture references (00–16) and episode-by-episode engineering notes (01–24)
├── gen/                 # Generated protobuf and gRPC Go stubs
├── internal/            # Domain packages (wallet, auth, transfer, notification, webhook, gateway, fx) & platform libs
├── loadtest/            # k6 transfer load script and PostgreSQL statement/saga analysis queries
├── neon.ts              # Neon declarative configuration (Lakebase Postgres & private payment-assets bucket)
├── proto/               # Protobuf service contracts validated with buf
└── scripts/             # Sample local traffic generator
```

---

## Quick Start (Docker Compose)

### Prerequisites
- Go `1.26+` (module targets `go 1.26.11`; `github.com/fiston-user/payments`)
- Docker & Docker Compose
- GNU `make` and OpenSSL (`sqlc`, `buf`, `migrate`, `kind`, `kubectl`, `helm` optional for codegen/K8s)

### 1. Generate Local Keys, Certificates, and Environment Config

```bash
cp .env.example .env    # local host overrides (gitignored; never commit real secrets)
make keys               # generates throwaway Ed25519 signing keys in secrets/
make certs              # generates development CA & mTLS certificates in secrets/tls/
```

> **Windows host note:** If a native Windows Redis service (`3.0.x`) already listens on port `6379`, map Compose's Redis 8 container to `127.0.0.1:6380:6379` via a gitignored `docker-compose.override.yml` and point `*_REDIS_URL` / `REDIS_TEST_URL` in `.env` to `:6380`. See [Environment Setup](docs/03-Environment-Setup.md) for details.

### 2. Start Infrastructure and Services

```bash
# Infrastructure only (Postgres 17, Redis 8, NATS JetStream, Mailpit, Jaeger, Prometheus, Grafana)
docker compose up -d --wait

# Full stack (infrastructure + one-shot migration containers + all 6 Distroless services)
docker compose --profile app up -d --build --wait
```

Once running, exercise end-to-end API flows via [`api/gateway.http`](api/gateway.http) (or `fx.http`, `transfers.http`, `risk.http`, `reports.http`, `webhooks.http`) and inspect local observability UIs:

| Tool | Address | Purpose |
|---|---|---|
| API Gateway | `http://localhost:8080` | Public REST entrypoint |
| Mailpit | `http://localhost:8025` | Captured outbound notification emails |
| Jaeger | `http://localhost:16686` | Distributed OpenTelemetry traces (HTTP, gRPC, NATS) |
| Prometheus | `http://localhost:9090` | Scraped Go runtime, HTTP/gRPC, outbox, and DB pool metrics |
| Grafana | `http://localhost:3000` | Pre-provisioned dashboards |

---

## Testing, Static Analysis & Chaos Verification

```bash
# Fast unit tests (no Docker required)
make test

# Static checks and contract linting
go vet ./...
go tool staticcheck ./...
go tool govulncheck ./...
buf lint

# Full integration suite against isolated Testcontainers (Postgres, Redis, NATS)
make test-integration
make test-race

# k6 load test against running Compose stack
make loadtest

# Toxiproxy chaos Game Day + post-chaos ledger invariant verification
make chaos-up
go run ./cmd/chaos -duration 3m -faults chaos/gameday.sh
```

---

## Kubernetes & Helm Deployment

The Helm chart in [`deploy/helm/payments`](deploy/helm/payments) deploys all six microservices, `PodDisruptionBudget`s, headless gRPC service discovery (`wallet-grpc`), and CPU autoscaling (`wallet` HPA `2`–`4` replicas):

```bash
helm lint deploy/helm/payments -f deploy/helm/payments/values-kind.yaml --set image.tag=dev
```

Database schema migrations run exclusively via single-pod `pre-install,pre-upgrade` Helm hook Jobs (`templates/migrate-job.yaml`, `completions: 1`, `parallelism: 1`) as each service's `*_owner` role before application `Deployment` pods roll out. See [Kubernetes & Helm](docs/12-Kubernetes-and-Helm.md) for kind cluster setup, `k8s-secrets`, and failed migration Job recovery procedures.

---

## Neon Cloud Integration (Lakebase Postgres & Private Object Storage)

The platform supports **Neon** for managed serverless PostgreSQL (`wallet`, `auth`, `transfer`, `notification`, `webhook`) and S3-compatible **Object Storage** (private bucket `payment-assets`) alongside local Docker Compose PostgreSQL.

- **Neon CLI Setup & Deploy**:
  ```bash
  npm i -g neon@latest
  neon login
  neon init -y --org-id <org-id> --project-id <project-id> --branch production --services postgres,object-storage
  neon config plan
  neon deploy
  ```
- **Pooled vs. Direct PostgreSQL Connections**:
  - `<SVC>_DATABASE_URL` points to Neon's **pooled** (`-pooler`) host using least-privilege `<svc>_app` roles for runtime `pgxpool.Pool` traffic.
  - `<SVC>_MIGRATION_DATABASE_URL` points to Neon's **direct** (unpooled) host using `<svc>_owner` roles for `-migrate` (`golang-migrate` advisory locks and `CREATE INDEX CONCURRENTLY`).
  - Session-scoped `pg_advisory_lock` (leader election) and outbox `LISTEN/NOTIFY` automatically use a direct `<svc>_app` connection (`postgres.DirectDSN` or `<SVC>_DIRECT_DATABASE_URL`).
- **Private Object Storage (`payment-assets`)**:
  - Configured in [`neon.ts`](neon.ts) (`access: "private"`) and accessed exclusively server-side via [`internal/platform/storage`](internal/platform/storage) (AWS SDK Go v2 S3, path-style SigV4) using Neon's `AWS_ENDPOINT_URL_S3`, `AWS_REGION`, `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, and `STORAGE_BUCKET`.
  - Authenticated `/v1/assets` endpoints (`internal/wallet/assets*.go`) authorize caller ownership, enforce MIME/extension/magic-byte/size validation, store metadata in `wallet.payment_assets`, prevent path traversal, issue short-lived presigned URLs, and clean up orphaned S3 objects on database errors.
  - Key prefixes: `disputes/{dispute_id}/`, `invoices/{invoice_id}/`, `receipts/{payment_id}/`, `merchant-documents/{merchant_id}/`, and `attachments/{resource_id}/`.
- **Local PostgreSQL Preservation**: Leaving `*_MIGRATION_DATABASE_URL` and `AWS_*` unset runs the full stack against local Docker Compose PostgreSQL without Neon credentials.

See the complete [Neon Setup & Operations Guide](docs/neon-setup.md) for role provisioning, migration commands, end-to-end validation, and troubleshooting.

---

## Documentation

Detailed system design guides and implementation notes live in [`docs/`](docs/00-Project-Overview.md):

- **Architecture & Core Design:** [Project Overview](docs/00-Project-Overview.md) · [System Architecture](docs/01-Architecture.md) · [Tech Stack](docs/02-Technology-Stack.md) · [Database Design](docs/04-Database-Design.md)
- **APIs & Distributed Flows:** [API Documentation](docs/05-API-Documentation.md) · [gRPC Communication](docs/06-gRPC-Communication.md) · [Event-Driven Architecture](docs/07-Event-Driven-Architecture.md) · [Saga Pattern](docs/08-Saga-Pattern.md)
- **Operations & Reliability:** [Environment Setup](docs/03-Environment-Setup.md) · [Neon Setup](docs/neon-setup.md) · [Testing Strategy](docs/09-Testing-Strategy.md) · [Observability](docs/10-Observability.md) · [Docker & CI/CD](docs/11-Docker-and-CI-CD.md) · [Kubernetes & Helm](docs/12-Kubernetes-and-Helm.md) · [Security](docs/13-Security.md) · [Performance](docs/14-Performance.md) · [Chaos Engineering](docs/15-Chaos-Engineering.md) · [Troubleshooting](docs/16-Troubleshooting.md)
- **Incremental Build Notes:** [`docs/episodes/episode-01.md`](docs/episodes/episode-01.md) – [`docs/episodes/episode-24.md`](docs/episodes/episode-24.md)

---

## License

Licensed under the [MIT License](LICENSE). Built as educational reference infrastructure based on the *Build a Production-Grade Payments Backend with Go Microservices* curriculum; review and harden secrets management, key rotation, and compliance controls before any production financial use.
