# Neon Integration Guide (Lakebase Postgres & Private Object Storage)

This document details how the Payments microservices platform integrates with **Neon** (Lakebase Postgres + S3-compatible Object Storage) while preserving local Docker Compose and Kubernetes/Helm development workflows.

---

## 1. Architecture Overview

| Capability | Neon Service | Payments Integration |
|---|---|---|
| **Service Databases** (`wallet`, `auth`, `transfer`, `notification`, `webhook`) | **Lakebase Postgres** (Branch `production`) | Separate database per service (`<svc>_owner` for migrations, least-privilege `<svc>_app` for runtime) |
| **Runtime Query Pools** | **Neon Pooled Endpoint** (`-pooler` hostname, PgBouncer) | `<SVC>_DATABASE_URL` used by `pgxpool.Pool` in each microservice |
| **Schema Migrations** | **Neon Direct Endpoint** (unpooled hostname) | `<SVC>_MIGRATION_DATABASE_URL` used by `-migrate` (`golang-migrate`, advisory locks, `CREATE INDEX CONCURRENTLY`) |
| **Session-Level Features** (`pg_advisory_lock`, `LISTEN/NOTIFY`) | **Neon Direct Endpoint** (`<svc>_app`) | Auto-derived via `postgres.DirectDSN` (or overridden via `WALLET_DIRECT_DATABASE_URL` / `TRANSFER_DIRECT_DATABASE_URL`) |
| **Payment Documents & Assets** | **Neon Object Storage** (Private bucket `payment-assets`) | `internal/platform/storage` (AWS SDK Go v2 S3, path-style SigV4) + `payment_assets` metadata table in `wallet` |

All Neon resources are declared in [`neon.ts`](../neon.ts). Local project linking is stored in gitignored `.neon`, and credentials are stored in gitignored `.env` / `.env.local`.

---

## 2. Neon CLI Setup & Authentication

### Install Neon CLI

```bash
npm i -g neon@latest
```

> **Node.js requirement:** The `neon` npm package requires **Node.js >= 20.19.0** (`neon skills` requires >= 22.20.0). If the host has an older Node.js runtime, either upgrade Node.js or download the official standalone `neon-<platform>` binary from [neondatabase/neon-pkgs releases](https://github.com/neondatabase/neon-pkgs/releases).

### Authenticate

```bash
neon login
# Check current session (never prints secrets)
neon me
```

For CI or non-interactive environments, supply `NEON_API_KEY` instead of browser login.

---

## 3. Project Initialization & Service Deployment

Initialize the repository against the Neon project and branch:

```bash
neon init -y \
  --org-id <org-id> \
  --project-id <project-id> \
  --branch production \
  --services postgres,object-storage
```

Because this is a pure Go repository without a Node.js application runtime, remove any unnecessary Node `package.json`, `package-lock.json`, or `node_modules` files if `neon init` scaffolds placeholder config stubs, and ensure `neon.ts` declares the `payment-assets` private bucket:

```ts
buckets: {
  "payment-assets": { access: "private" },
}
```

Preview and deploy Neon configuration, then pull branch environment variables:

```bash
neon config plan
neon deploy
```

`neon deploy` reconciles declared services on the linked branch and updates `.env` (if present, otherwise `.env.local`) with Neon-managed variables (`DATABASE_URL`, `DATABASE_URL_UNPOOLED`, `NEON_BRANCH`, `NEON_BRANCH_ID`, `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_ENDPOINT_URL_S3`, `AWS_REGION`).

---

## 4. Multi-Service PostgreSQL Provisioning

Payments preserves its **database-per-service** isolation (`wallet`, `auth`, `transfer`, `notification`, `webhook`) and two-role separation (`<svc>_owner` vs. `<svc>_app`).

### Provision Databases and Least-Privilege Roles

For each service (`wallet`, `auth`, `transfer`, `notification`, `webhook`):

```bash
# 1. Create schema-owner role (used only for migrations)
neon roles create --branch production --name <svc>_owner

# 2. Create service database owned by <svc>_owner
neon databases create --branch production --name <svc> --owner-name <svc>_owner

# 3. Create scoped least-privilege runtime role (no DDL, no neon_superuser)
neon roles create --branch production --name <svc>_app --access read_write --database <svc>
```

Restrict cross-database `CONNECT` access (mirroring `deploy/postgres/01-create-databases.sql`):

```sql
REVOKE CONNECT ON DATABASE <svc> FROM PUBLIC;
GRANT CONNECT ON DATABASE <svc> TO <svc>_owner, <svc>_app, neondb_owner;
```

Retrieve pooled runtime URLs and direct migration URLs without printing secrets into logs:

```bash
# Pooled runtime DSN (<svc>_app)
neon connection-string production --database-name <svc> --role-name <svc>_app --pooled

# Direct migration DSN (<svc>_owner)
neon connection-string production --database-name <svc> --role-name <svc>_owner
```

---

## 5. Connection Management & Environment Variables

### Pooled vs. Direct Connections

| Variable | Connection Type | Role | Purpose |
|---|---|---|---|
| `<SVC>_DATABASE_URL` | Neon **Pooled** (`-pooler`) | `<svc>_app` | Runtime `pgxpool.Pool` queries (`wallet`, `auth`, `transfer`, `notification`, `webhook`) |
| `<SVC>_MIGRATION_DATABASE_URL` | Neon **Direct** (no `-pooler`) | `<svc>_owner` | `-migrate` (`golang-migrate` advisory locks, `CREATE INDEX CONCURRENTLY`, `REVOKE`/`GRANT`) |
| `WALLET_DIRECT_DATABASE_URL`, `TRANSFER_DIRECT_DATABASE_URL` *(optional)* | Neon **Direct** (no `-pooler`) | `<svc>_app` | Leader election (`pg_advisory_lock`) and outbox `LISTEN/NOTIFY`; auto-derived from `<SVC>_DATABASE_URL` via `postgres.DirectDSN` when omitted |

> **Why direct connections are required for migrations and session features:** Neon's pooled host routes through PgBouncer in **transaction mode**, which does not support session-level `pg_advisory_lock`, `LISTEN/NOTIFY`, or `CREATE INDEX CONCURRENTLY` across pooled backends.

### Neon Environment Variable Names (No Secret Values)

- **Provider Switch**: `DATABASE_PROVIDER` (`local`, `neon`, or empty for direct/legacy Compose & Helm pass-through)
- **Database URLs**: `WALLET_DATABASE_URL`, `WALLET_MIGRATION_DATABASE_URL`, `AUTH_DATABASE_URL`, `AUTH_MIGRATION_DATABASE_URL`, `TRANSFER_DATABASE_URL`, `TRANSFER_MIGRATION_DATABASE_URL`, `NOTIFICATION_DATABASE_URL`, `NOTIFICATION_MIGRATION_DATABASE_URL`, `WEBHOOK_DATABASE_URL`, `WEBHOOK_MIGRATION_DATABASE_URL`
- **Shared Neon Fallback Inputs** *(used with `DATABASE_PROVIDER=neon` when service URLs are unset)*: `PGUSER`, `PGPASSWORD`, `NEON_POOLER_HOST`, `NEON_DIRECT_HOST`, `DATABASE_URL` *(points only to `neondb`; rewritten safely per service via `net/url`)*, `DATABASE_URL_UNPOOLED`
- **Optional Runtime Direct Overrides**: `WALLET_DIRECT_DATABASE_URL`, `TRANSFER_DIRECT_DATABASE_URL`
- **Environment-Driven Pool Tuning**: `<SVC>_DB_MAX_CONNS`, `<SVC>_DB_MIN_CONNS`, `DB_POOL_MAX_CONNS`, `DB_POOL_MIN_CONNS` (`0` default for Neon), `DB_POOL_MAX_CONN_LIFETIME`, `DB_POOL_MAX_CONN_IDLE_TIME` (`5m` default for Neon), `DB_POOL_HEALTH_CHECK_PERIOD`, `DB_CONNECT_TIMEOUT` (`10s` default)
- **Neon Object Storage**: `AWS_ENDPOINT_URL_S3`, `AWS_REGION`, `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `STORAGE_BUCKET` (`payment-assets`), `STORAGE_MAX_BYTES` (`5242880`), `STORAGE_URL_TTL` (`5m`)

All Neon PostgreSQL DSNs use `sslmode=require` (and `channel_binding=require` as generated by Neon CLI). Service binaries automatically load `.env.local` and `.env` when present without overriding exported process environment variables.

---

## 6. Running Database Migrations

Build or run each service with `-migrate`. When `<SVC>_MIGRATION_DATABASE_URL` is set, `-migrate` uses it automatically; otherwise it falls back to `<SVC>_DATABASE_URL` for local Docker Compose and legacy Helm setups.

```bash
go run ./cmd/wallet -migrate
go run ./cmd/auth -migrate
go run ./cmd/transfer -migrate
go run ./cmd/notification -migrate
go run ./cmd/webhook -migrate
```

In Kubernetes (`deploy/helm/payments/templates/migrate-job.yaml`), each `<service>-db` Secret's `url` key holds the pooled runtime `<svc>_app` DSN and `owner-url` holds the direct `<svc>_owner` DSN, injected into `<SVC>_MIGRATION_DATABASE_URL` during `pre-install`/`pre-upgrade` Jobs.

---

## 7. Private Object Storage (`payment-assets`)

### Bucket & Key Prefix Structure

Bucket `payment-assets` is configured with `access: "private"`. It uses object-key prefixes (not separate buckets):

```text
payment-assets/
├── disputes/{dispute_id}/{uuid}.{ext}
├── invoices/{invoice_id}/{uuid}.{ext}
├── receipts/{payment_id}/{uuid}.{ext}
├── merchant-documents/{merchant_id}/{uuid}.{ext}
└── attachments/{resource_id}/{uuid}.{ext}
```

### Security & Lifecycle Controls

- **Private-only bucket:** All S3 operations authenticate server-side using `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_ENDPOINT_URL_S3`, `AWS_REGION` with `UsePathStyle = true` and SigV4. Credentials are never sent to clients.
- **Authenticated & authorized backend routes (`/v1/assets`):**
  - `POST /v1/assets` — authenticated multipart upload (validates category, resource ID, filename, extension, MIME allowlist, `http.DetectContentType` magic bytes, and size limit).
  - `POST /v1/assets/presign` + `POST /v1/assets/{id}/complete` — creates a `pending` metadata row, issues a short-lived presigned `PUT` URL, and verifies via S3 `HeadObject` (including byte-size verification) before marking `ready`.
  - `GET /v1/assets/{id}` — returns metadata only to the owning `owner_id`.
  - `GET /v1/assets/{id}/url` — issues a short-lived presigned `GET` URL (`STORAGE_URL_TTL`, max `15m`) with `Content-Disposition: attachment` only to the owner.
  - `GET /v1/assets/{id}/download` — streams bytes through the authorized Go backend with `X-Content-Type-Options: nosniff` and `Cache-Control: no-store`.
  - `DELETE /v1/assets/{id}` — verifies ownership, deletes from Neon Object Storage, and marks the PostgreSQL row `deleted`.
- **Metadata in PostgreSQL & orphan safety:** `wallet.payment_assets` stores metadata (`status`: `pending | ready | failed | deleted`, `sha256`, `object_key`), never file bytes. If the PostgreSQL ready-update fails after S3 `PutObject`, `AssetService.Upload` executes a compensating `DeleteObject` to prevent orphaned objects.

---

## 8. Switching Between Local PostgreSQL and Neon

Local development remains 100% functional without Neon credentials:

- **Local PostgreSQL + Docker Compose (`DATABASE_PROVIDER=local`):** Set `DATABASE_PROVIDER=local` (default in [`.env.example`](../.env.example)), keep `*_DATABASE_URL` pointed at `postgres://<svc>_app:<svc>_app@localhost:5432/<svc>?sslmode=disable`, and leave `AWS_*` unset. Even if Neon hosts or URLs remain elsewhere in `.env`, `DATABASE_PROVIDER=local` ignores them and connects locally. Run `docker compose up -d --wait`. `/v1/assets` cleanly reports `503 storage_unavailable` while all other wallet/payment endpoints operate normally.
- **Neon Cloud (`DATABASE_PROVIDER=neon`):** Set `DATABASE_PROVIDER=neon` and configure either least-privilege per-service `*_DATABASE_URL` (`<svc>_app`, `-pooler`) + `*_MIGRATION_DATABASE_URL` (`<svc>_owner`, direct) or shared `PGUSER`/`PGPASSWORD`/`NEON_POOLER_HOST`/`NEON_DIRECT_HOST` (+ `AWS_*` for Object Storage) in `.env`.

Check connectivity against the active provider before running migrations or starting services:

```bash
go run ./cmd/auth -verify-db
go run ./cmd/wallet -verify-db
go run ./cmd/transfer -verify-db
go run ./cmd/notification -verify-db
go run ./cmd/webhook -verify-db
```

---

## 9. Testing & Validation

```bash
# Unit tests (no Docker or Neon credentials required)
go vet ./...
go test -short -count=1 ./...
go build ./...

# Static validation for Compose & Helm
docker compose config -q
helm lint deploy/helm/payments -f deploy/helm/payments/values-kind.yaml --set image.tag=dev
```

For Neon end-to-end validation:
1. Run `-migrate` against each service's direct `*_MIGRATION_DATABASE_URL` and verify `schema_migrations` (`dirty = false`).
2. Verify runtime pooled connectivity, cross-DB `CONNECT` denial, and append-only table protections using `*_DATABASE_URL` (`*_app` roles).
3. Test `POST /v1/assets`, `GET /v1/assets/{id}/download`, `GET /v1/assets/{id}/url`, `POST /v1/assets/presign`, unauthorized rejection (`401`/`404`/anonymous S3 `403`), and `DELETE /v1/assets/{id}` against `payment-assets` with synthetic test payloads and clean up all test objects/rows afterward.

---

## 10. Troubleshooting

- **`neon` CLI fails with Node.js version error (`requires Node.js 20.19 or newer`):** Upgrade Node.js to 20.19+ / 22+ or use the official standalone `neon-<platform>` release binary.
- **`neon config plan` fails with `Cannot find module '@neon/config/v1'`:** Ensure no placeholder `@neon/config@0.0.0` `node_modules` directory exists in the Go repo root; the `neon` CLI resolves `@neon/config/v1` from its built-in bundle when `node_modules/@neon/config` is absent.
- **`CREATE INDEX CONCURRENTLY` or `pg_advisory_lock` errors:** Verify `<SVC>_MIGRATION_DATABASE_URL` uses the **direct** (non-`-pooler`) endpoint and `WALLET_DIRECT_DATABASE_URL` / `postgres.DirectDSN` is not routed through PgBouncer.
- **Neon S3 `403 AccessDenied` or `SignatureDoesNotMatch`:** Verify `UsePathStyle` is enabled, `AWS_REGION` matches the Neon project region (`us-east-2`), and the branch credential includes both `storage:read` and `storage:write` scopes.
- **Cold-start connection timeout:** Neon scales idle computes to zero; `postgres.NewPool` uses a `10s` connect/ping timeout to tolerate compute resume.
