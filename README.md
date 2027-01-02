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
- Go `1.26+` (module targets `go 1.26.12`; `github.com/fiston-user/payments`)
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

# k6 load tests against running Compose stack
make loadtest
make loadtest-intelligence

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

The platform supports **Neon PostgreSQL** for its five isolated microservice databases (`auth`, `wallet`, `transfer`, `notification`, `webhook`) and **Neon Object Storage** (private bucket `payment-assets`) alongside the existing local Docker Compose and Kubernetes PostgreSQL setups.

> **Important note on `neondb` vs. service databases:** A newly created Neon project provides one default `DATABASE_URL` pointing to `neondb`. This platform maintains a strict **database-per-service** boundary (`auth`, `wallet`, `transfer`, `notification`, `webhook`), so service-specific runtime (`*_DATABASE_URL`) and migration (`*_MIGRATION_DATABASE_URL`) URLs must target those five service databases—not `neondb`.

### 1. Neon Project & Branch Setup

1. Install and authenticate the Neon CLI (or use the Neon Console):
   ```bash
   npm i -g neon@latest
   neon login
   neon init -y --org-id <org-id> --project-id <project-id> --branch production --services postgres,object-storage
   neon config plan
   neon deploy
   ```

### 2. Required PostgreSQL Databases & Least-Privilege Roles

On branch `production`, each microservice owns an independent database (`auth`, `wallet`, `transfer`, `notification`, `webhook`) with two roles:
- `<svc>_owner`: database owner used exclusively for `-migrate` DDL jobs.
- `<svc>_app`: least-privilege runtime role (`CONNECT` restricted to its own database only; DDL and append-only ledger/audit updates revoked).

See [Neon Setup & Operations Guide](docs/neon-setup.md) for the exact `neon databases create`, `neon roles create`, and `REVOKE CONNECT ... FROM PUBLIC` commands.

### 3. Obtaining Pooled and Direct Connection URLs

Always retrieve verified endpoints from Neon CLI/dashboard rather than guessing hostnames (never paste credentials into source control):

```bash
# Pooled endpoint (-pooler) for runtime pgxpool traffic (<svc>_app)
neon connection-string production --database-name <svc> --role-name <svc>_app --pooled

# Direct endpoint (unpooled) for migrations, advisory locks, and LISTEN/NOTIFY (<svc>_owner)
neon connection-string production --database-name <svc> --role-name <svc>_owner
```

All Neon connections require SSL (`sslmode=require`, preserving `channel_binding=require`).

### 4. Environment Variable Configuration

Each Go service automatically loads `.env.local` and `.env` (if present, without overriding exported process environment variables). Copy [`.env.example`](.env.example) to `.env` (gitignored) and populate placeholders only with real secrets locally:

- **Database provider toggle:** `DATABASE_PROVIDER=local` or `DATABASE_PROVIDER=neon` (leave unset for legacy/Compose/Helm URL pass-through).
- **Per-service runtime (pooled):** `AUTH_DATABASE_URL`, `WALLET_DATABASE_URL`, `TRANSFER_DATABASE_URL`, `NOTIFICATION_DATABASE_URL`, `WEBHOOK_DATABASE_URL`.
- **Per-service migration (direct):** `AUTH_MIGRATION_DATABASE_URL`, `WALLET_MIGRATION_DATABASE_URL`, `TRANSFER_MIGRATION_DATABASE_URL`, `NOTIFICATION_MIGRATION_DATABASE_URL`, `WEBHOOK_MIGRATION_DATABASE_URL`.
- **Shared Neon fallback inputs (used with `DATABASE_PROVIDER=neon` when service URLs are omitted):** `PGUSER`, `PGPASSWORD`, `NEON_POOLER_HOST`, `NEON_DIRECT_HOST`, `DATABASE_URL`, `DATABASE_URL_UNPOOLED` (URLs are constructed safely with Go's `net/url` package so special password characters are escaped).
- **Pool tuning:** `<SVC>_DB_MAX_CONNS`, `<SVC>_DB_MIN_CONNS`, `DB_POOL_MAX_CONNS`, `DB_POOL_MIN_CONNS` (`0` default for Neon), `DB_POOL_MAX_CONN_LIFETIME`, `DB_POOL_MAX_CONN_IDLE_TIME` (`5m` default for Neon), `DB_POOL_HEALTH_CHECK_PERIOD`, `DB_CONNECT_TIMEOUT` (`10s` default).
- **Private Object Storage (`payment-assets`):** `AWS_ENDPOINT_URL_S3`, `AWS_REGION`, `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `STORAGE_BUCKET`, `STORAGE_MAX_BYTES`, `STORAGE_URL_TTL`.

### 5. Running Go Services & Verifying Connectivity Locally

Verify database connectivity, identity, PostgreSQL version, and TLS without printing secrets or needing NATS/Redis/certs running:

```bash
go run ./cmd/auth -verify-db
go run ./cmd/wallet -verify-db
go run ./cmd/transfer -verify-db
go run ./cmd/notification -verify-db
go run ./cmd/webhook -verify-db
```

Start the supporting local infrastructure (Redis/NATS/Mailpit via Compose) and run any binary (`go run ./cmd/auth`, `go run ./cmd/wallet`, etc.) with `.env` populated.

### 6. Selecting Neon vs. Local PostgreSQL

- **Local PostgreSQL (`DATABASE_PROVIDER=local`):** Keeps all local Docker Compose URLs (`localhost:5432` / `postgres:5432`, `sslmode=disable`) and ignores shared Neon hosts without requiring internet access. Leave `AWS_*` unset to run locally without Object Storage (`/v1/assets` returns `503 storage_unavailable`).
- **Neon (`DATABASE_PROVIDER=neon`):** Routes runtime pools through Neon's `-pooler` endpoint (`MinConns=0`, `MaxConnIdleTime=5m`, SSL enforced) and automatically derives unpooled direct DSNs for `jobs.Elector` advisory locks and `outbox.Relay` `LISTEN/NOTIFY` (`postgres.DirectDSN` / `<SVC>_DIRECT_DATABASE_URL`).

### 7. Running Database Migrations

Migrations use `golang-migrate` (`pgx5://`), PostgreSQL advisory locks, and `CREATE INDEX CONCURRENTLY` (`db/wallet/migrations/000010_entries_by_time.up.sql`), so they **must** target Neon's **direct (unpooled)** endpoint (`*_MIGRATION_DATABASE_URL` rejects `-pooler` hosts):

```bash
go run ./cmd/auth -migrate
go run ./cmd/wallet -migrate
go run ./cmd/transfer -migrate
go run ./cmd/notification -migrate
go run ./cmd/webhook -migrate
```

### 8. Configuring Kubernetes Secrets

Do not put database URLs or passwords into ConfigMaps or Helm `values.yaml`. Create one Secret per database service containing the pooled runtime URL (`url`) and direct migration owner URL (`owner-url`):

```bash
for svc in auth wallet transfer notification webhook; do
  kubectl create secret generic "${svc}-db" \
    --from-literal=url="$(neon connection-string production --database-name "${svc}" --role-name "${svc}_app" --pooled)" \
    --from-literal=owner-url="$(neon connection-string production --database-name "${svc}" --role-name "${svc}_owner")" \
    --dry-run=client -o yaml | kubectl apply -f -
done
```

### 9. Private Object Storage (`payment-assets`)

- Configured in [`neon.ts`](neon.ts) (`access: "private"`) and accessed exclusively server-side via [`internal/platform/storage`](internal/platform/storage) (AWS SDK Go v2 S3, path-style SigV4) with authenticated `/v1/assets` endpoints (`internal/wallet/assets*.go`), MIME/magic-byte/size validation, `wallet.payment_assets` metadata persistence, short-lived presigned URLs, and orphan S3 cleanup.
- Supported prefixes: `disputes/{dispute_id}/`, `invoices/{invoice_id}/`, `receipts/{payment_id}/`, `merchant-documents/{merchant_id}/`, and `attachments/{resource_id}/`.

### 10. Troubleshooting & Security Best Practices

- **Security:** Never commit `.env`, `.env.local`, `.neon`, or `secrets/`; never expose credentials or raw DSNs in logs (`postgres.RedactDSN` strips passwords on errors); rotate any exposed Neon credentials immediately and update Secrets before deployment.
- **Troubleshooting:**
  - *`-pooler` migration error:* Ensure `*_MIGRATION_DATABASE_URL` (or `NEON_DIRECT_HOST`) points to the unpooled host, not `-pooler`.
  - *Cold-start timeouts:* Increase `DB_CONNECT_TIMEOUT` (default `10s`) if suspended computes take longer to wake.
  - *Role permission errors (`42501`):* Verify runtime roles use `*_app` while schema changes/grants run as `*_owner`.

See the complete [Neon Setup & Operations Guide](docs/neon-setup.md) for detailed provisioning, pool sizing, end-to-end validation, and CLI recovery steps.

---

## Payment Links & Hosted Checkout (Milestone 3)

Paynest includes native **Payment Links**, lightweight Go server-rendered **Hosted Checkout** (`/pay/{public_id}` & `/checkout/{session_token}`), atomic **Paynest Wallet** checkout payments, a vendor-neutral **Payment Provider Adapter & Deterministic Sandbox** (`internal/provider/sandbox`), **inbound/outbound Webhooks**, **leader-elected expiration jobs**, and **SQL merchant analytics** (`GET /v1/analytics/payments`, `GET /v1/payments/report.csv`).

- **Supported Checkout Currencies:** `INR`, `USD`, `EUR`, `GBP`, `JPY` (integer minor units everywhere; zero float arithmetic).
- **Schema Extensions:** `wallet` migrations `000012`–`000013` (`payment_links`, `checkout_sessions`, `payments`, `payment_state_events`, `provider_attempts`, `INR` & `provider_clearing` ledger accounts) and `webhook` migration `000002` (`provider_webhook_events`).
- **API & Architecture Docs:** [`docs/milestone-3/`](docs/milestone-3/architecture-audit.md) · [`api/openapi-milestone3.yaml`](api/openapi-milestone3.yaml) · [`api/payment-links.http`](api/payment-links.http)

---

## Escrow & Split Payments (Milestone 6)

Paynest extends the existing `wallet` service (`internal/escrow`), double-entry ledger, `checkout`, `routing`, `provider`, `webhook`, `notification`, and `gateway` pipelines with financial-grade escrow holds and multi-party split payouts without adding any microservice or parallel ledger:

- **Escrow Lifecycle & Ledger Holds:** Formal state machine (`CREATED` -> `AWAITING_PAYMENT` -> `FUNDED` / `HELD` -> `PARTIALLY_RELEASED` / `RELEASED` / `PARTIALLY_REFUNDED` / `REFUNDED` / `DISPUTED` / `EXPIRED` / `CANCELLED` / `FAILED`) backed by dedicated system ledger accounts (`escrow_clearing`, `escrow_holds`, `refund_liability`, `beneficiary_payable`, `escrow_fees`) and non-spendable hold accounting (`GET /v1/wallets/{id}/escrow-balance`).
- **Deterministic Split Allocation Engine:** Rational `math/big` calculation supporting percentage (`bps` and exact decimals), fixed minor units, mixed allocations, platform fees, configurable remainder policies (`first_priority`, `largest_share`, `designated_beneficiary`, `merchant`, `exact_match`), and immutable split configuration versions & historical allocation snapshots (`internal/escrow/split.go`).
- **Capability-Gated Provider & Payout Orchestration:** Explicit capability checks (`SupportsDelayedCapture`, `SupportsPartialCapture`, `SupportsPayouts`, `SupportsPayoutStatusLookup`, `SupportsPayoutReversal`), pre-retry upstream status verification on ambiguous timeouts (`UNKNOWN`), fencing-token worker lease recovery, idempotency keys, and full 7-check ledger reconciliation.
- **API & Docs:** [`docs/milestone-6/`](docs/milestone-6/completion-report.md) · [`api/openapi-milestone6.yaml`](api/openapi-milestone6.yaml) · [`api/escrow-split.http`](api/escrow-split.http) · [`deploy/prometheus/alerts-escrow.yml`](deploy/prometheus/alerts-escrow.yml) · [`scripts/milestone6-demo.ps1`](scripts/milestone6-demo.ps1)

---

## Approval Workflow & Maker-Checker Controls (Milestone 7)

Paynest extends `cmd/wallet` ([`internal/approval`](internal/approval/service.go)) with configurable, enterprise maker-checker governance across refunds, escrow releases/refunds, split configuration changes, beneficiary payouts, wallet transfers, subscriptions, and policy activations:

- **Versioned Policy Engine & State Machine:** Sequential and parallel multi-level stages, currency-explicit minor-unit thresholds, deterministic priority matching, immutable policy version snapshots (`policy_version_id`), and strict 12-state transitions (`DRAFT` -> `PENDING_APPROVAL` -> `IN_REVIEW` -> `APPROVED` -> `EXECUTION_QUEUED` -> `EXECUTING` -> `EXECUTION_SUCCEEDED` / `EXECUTION_FAILED` / `EXECUTION_REQUIRES_REVIEW`).
- **Live Server-Side RBAC & Tamper Protection:** Per-merchant memberships (`merchant_memberships`) and suspension controls (`merchant_controls`) checked live on every decision and dispatch, canonical SHA-256 + HMAC snapshot verification (`WALLET_APPROVAL_HMAC_KEY`), separation of duties (blocking maker self-approval, beneficiary self-approval, policy-creator self-activation, self-privilege escalation, and service account approvals), and time-bounded delegations inheriting maker-checker rules.
- **Durable Execution & Standalone Payment Refunds:** Worker lease recovery with monotonic fencing tokens (`approval-worker`), auto-expiry and escalation sweeps, outbox-backed notifications and webhooks, and standalone checkout refunds (`POST /v1/payments/{id}/refund`, `payment_refunds` reconciled in `refund_liability`).
- **API & Docs:** [`docs/milestone-7/`](docs/milestone-7/completion-report.md) · [`api/openapi-milestone7.yaml`](api/openapi-milestone7.yaml) · [`api/approvals.http`](api/approvals.http) · [`deploy/prometheus/alerts-approval.yml`](deploy/prometheus/alerts-approval.yml) · [`scripts/milestone7-demo.ps1`](scripts/milestone7-demo.ps1)

---

## Disputes & Chargeback Management (Milestone 8)

Paynest extends `cmd/wallet` ([`internal/dispute`](internal/dispute/service.go)), double-entry ledger, `checkout`, `escrow`, `approval`, `webhook`, `notification`, and `gateway` pipelines with a full-lifecycle financial dispute & chargeback engine:

- **Dispute Categories & Strict State Machine:** Separates `internal_dispute`, `provider_dispute`, and `card_chargeback` across 18 validated states (`OPEN`, `UNDER_REVIEW`, `EVIDENCE_REQUIRED`, `READY_FOR_SUBMISSION`, `SUBMITTED`, `WON`, `LOST`, `PARTIALLY_WON`, `WITHDRAWN`, `CLOSED`, `EXPIRED`, `REQUIRES_RECONCILIATION`) with strict external outcome provenance enforcement (`outcome_source`).
- **Private Versioned Evidence & Fenced Submissions:** Validates magic bytes & rejects executables (`MZ`/`ELF`/`#/`/`<script`/`<svg`), computes SHA-256 checksums, supports optional ClamAV TCP streaming (`DISPUTE_CLAMAV_ADDR`, transparently reporting `skipped_unavailable` when unconfigured), stores files in private object storage (`STORAGE_BUCKET`), audits every access (`dispute_evidence_access_log`), locks submitted evidence packages (`package_version` + `manifest_sha256`), and verifies upstream status before retrying `UNKNOWN` submission timeouts.
- **Double-Entry Financial Impact & Reconciliation:** Tracks temporary withholds (`dispute_withheld`), confirmed losses (`chargeback_loss` / `provider_clearing` without double-debiting withheld funds), explicit fees (`dispute_fee_expense`), separated `WON` vs `RETURN_PENDING`/`RETURNED` settlements, compensating reversals, 4 continuous ledger reconciliation invariants, M7 maker-checker gating (`dispute.*`), escrow dispute holds, and Prometheus alert rules (`deploy/prometheus/alerts-dispute.yml`).
- **API & Docs:** [`docs/milestone-8/`](docs/milestone-8/completion-report.md) · [`api/openapi-milestone8.yaml`](api/openapi-milestone8.yaml) · [`api/disputes.http`](api/disputes.http) · [`deploy/prometheus/alerts-dispute.yml`](deploy/prometheus/alerts-dispute.yml) · [`scripts/milestone8-demo.ps1`](scripts/milestone8-demo.ps1)

---

## Financial Intelligence, Categorization, Budgets & Savings Goals (Milestone 9)

Paynest extends `cmd/wallet` ([`internal/intelligence`](internal/intelligence/types.go)), `notification`, `webhook`, `gateway`, and `checkout` pipelines with an event-driven financial analytics, deterministic categorization, budget alerting, and savings goals engine:

- **Event-Driven Analytics Read Models & Strict Multi-Currency Accounting:** Consumes `WALLET` (`wallet.events.>`, including additive `wallet.payment.refunded.v1`) and `TRANSFER` (`transfer.events.>`) JetStream streams idempotently (`analytics_processed_events` + canonical `fact_key` deduplication) into `analytics_transaction_facts`, `analytics_daily_metrics`, `analytics_monthly_metrics`, and `analytics_category_spending` on the `reports` bulkhead pool without mutating the double-entry ledger. Isolates currencies strictly (`INR`, `USD`, `EUR`, `GBP`, `JPY`, `KWD`), preserves `pending`/`failed`/`self_transfer` exclusions, supports IANA timezones, DST/leap-year reporting periods, safe zero-denominator comparisons, optional point-in-time FX converted overviews (`analytics_fx_rates`), and formula-safe CSV/JSON exports.
- **Deterministic Categorization & Sticky Overrides:** Seeds 19 system categories distinctly separated from accounting accounts alongside tenant custom categories (`DELETE` soft-archives cleanly), applying strict 5-tier precedence (`user_override > tenant_rule > verified_merchant > system_rule > optional opt-in redacted ai_classifier`) where user manual overrides remain sticky across rule updates and historical backfills.
- **Budgets, Deduplicated Alerts & Savings Goals:** Supports monthly, weekly, and custom budgets with historical `budget_periods` snapshots, refund offsets, outbox-driven threshold notifications (`BudgetThresholdReached`, deduplicated via `UNIQUE (budget_period_id, threshold_pct)`), plus tracking-only vs real ledger-backed (`wallet.Service.Transfer`) savings goals (`SavingsGoalCompleted`) enforced by database check constraints.
- **Resumable Historical Backfill, Reconciliation & Observability:** Runs non-locking keyset-paginated backfills (`dry_run` + cursor resume), reconciles read models against authoritative `payments`, `payment_refunds`, `payout_instructions`, and `analytics_daily_metrics` into `analytics_reconciliation_exceptions`, and ships Grafana dashboard [`financial-intelligence.json`](deploy/grafana/dashboards/financial-intelligence.json), Prometheus alerts [`alerts-intelligence.yml`](deploy/prometheus/alerts-intelligence.yml), OpenAPI [`openapi-milestone9.yaml`](api/openapi-milestone9.yaml), and k6 workload [`loadtest/intelligence.js`](loadtest/intelligence.js).
- **API & Docs:** [`docs/milestone-9/`](docs/milestone-9/README.md) · [`api/openapi-milestone9.yaml`](api/openapi-milestone9.yaml) · [`api/intelligence.http`](api/intelligence.http) · [`deploy/prometheus/alerts-intelligence.yml`](deploy/prometheus/alerts-intelligence.yml) · [`loadtest/intelligence.js`](loadtest/intelligence.js)

---

## Documentation

Detailed system design guides and implementation notes live in [`docs/`](docs/00-Project-Overview.md):

- **Architecture & Core Design:** [Project Overview](docs/00-Project-Overview.md) · [System Architecture](docs/01-Architecture.md) · [Tech Stack](docs/02-Technology-Stack.md) · [Database Design](docs/04-Database-Design.md)
- **APIs & Distributed Flows:** [API Documentation](docs/05-API-Documentation.md) · [gRPC Communication](docs/06-gRPC-Communication.md) · [Event-Driven Architecture](docs/07-Event-Driven-Architecture.md) · [Saga Pattern](docs/08-Saga-Pattern.md)
- **Operations & Reliability:** [Environment Setup](docs/03-Environment-Setup.md) · [Neon Setup](docs/neon-setup.md) · [Testing Strategy](docs/09-Testing-Strategy.md) · [Observability](docs/10-Observability.md) · [Docker & CI/CD](docs/11-Docker-and-CI-CD.md) · [Kubernetes & Helm](docs/12-Kubernetes-and-Helm.md) · [Security](docs/13-Security.md) · [Performance](docs/14-Performance.md) · [Chaos Engineering](docs/15-Chaos-Engineering.md) · [Troubleshooting](docs/16-Troubleshooting.md)
- **Engineering Audit & CI Verification (`2027-01-02`):** [`docs/engineering-audit/`](docs/engineering-audit/repository-audit.md) · [CI Failure Analysis](docs/engineering-audit/ci-failure-analysis.md) · [Security & Vulnerability Report](docs/engineering-audit/security-vulnerability-report.md) · [Test Results](docs/engineering-audit/test-results.md) · [Production Readiness Checklist](docs/engineering-audit/production-readiness-checklist.md) · [Known Issues](docs/engineering-audit/known-issues.md)
- **Incremental Build Notes:** [`docs/episodes/episode-01.md`](docs/episodes/episode-01.md) – [`docs/episodes/episode-24.md`](docs/episodes/episode-24.md)

---

## License

Licensed under the [MIT License](LICENSE). Built as educational reference infrastructure based on the *Build a Production-Grade Payments Backend with Go Microservices* curriculum; review and harden secrets management, key rotation, and compliance controls before any production financial use.
