# Milestone 3: Architecture Audit & Design Plan

**Repository:** `Architag1503/Payments` (`payments/`)  
**Audit Date:** 2026-12-28  
**Branch:** `feature/milestone-3-payment-links-checkout`

---

## 1. Milestone 1 Prerequisite Verification

Before modifying any code, Milestone 1 prerequisites were verified against both **Neon PostgreSQL** (`cold-dream-69062281`, branch `production` / `br-cool-fire-bo310kna`) and **local Docker PostgreSQL** (`postgres:17-alpine`):

| Check | Result | Verified Evidence |
|---|---|---|
| Five Neon databases exist | **PASS** | Neon MCP `list_postgres_databases`: `wallet` (`wallet_owner`), `auth` (`auth_owner`), `transfer` (`transfer_owner`), `notification` (`notification_owner`), `webhook` (`webhook_owner`) |
| Neon Object Storage bucket | **PASS** | Neon MCP `list_storage_buckets`: `payment-assets` (`access_level: private`) |
| Pooled & direct DSNs + SSL/TLS | **PASS** | All 5 binaries passed `-verify-db` (`wallet`, `auth`, `transfer`, `notification`, `webhook`) over TLS 1.3 (`ssl_in_use=true`) using `<svc>_app` roles |
| Migrations & E2E Neon test | **PASS** | `NEON_E2E=1 go test -v ./internal/neone2e -run TestNeonIntegration` passed (`wallet` v11, `auth` v3, `transfer` v5, `notification` v1, `webhook` v1, cross-DB denial `SQLSTATE 42501`, append-only denials, pooled CRUD, direct advisory lock, S3 upload/download/presign/delete) |
| Local Docker Postgres & infra | **PASS** | `docker compose` infra running (`postgres:17-alpine`, `redis:8-alpine`, `nats:2.11-alpine`, `mailpit:v1.27`); all 5 local DBs passed `-verify-db` with `DATABASE_PROVIDER=local`; `wallet` local schema synced to v11 |

All Milestone 1 prerequisites are satisfied.

---

## 2. Existing Six-Service Architecture

| Service | Entrypoint | Ports | Database & App Role | Current Responsibilities |
|---|---|---|---|---|
| **gateway** | `cmd/gateway` | `:8080` public, `:9080` metrics, `:9088` mTLS internal | None (Redis `:6379`) | Ed25519 JWT verification (`authn.Verifier`), Redis Lua token-bucket rate limiting (by IP & user), request timeouts, security headers, CORS, reverse proxy (`httputil.ReverseProxy`), gRPC adapter for wallet routes |
| **auth** | `cmd/auth` | `:8082` HTTP, `:9082` mTLS internal | `auth` (`auth_app`, v3) | Registration, Argon2id password hashing, EdDSA JWT signing (`iss=payments-auth`, `aud=payments-api`), rotating refresh tokens with reuse detection, RBAC `roles` (`reviewer`), internal user lookup for notifications |
| **wallet** | `cmd/wallet` | `:8081` HTTP, `:9081` gRPC mTLS, `:9091` HTTP mTLS | `wallet` (`wallet_app`, v11) | Double-entry ledger (`accounts`, `transactions`, `entries`, `account_balances`), deposits, P2P wallet transfers, `holds` (`Hold`/`Capture`/`Release`), `fx_quotes` & multi-currency conversion, `idempotency_keys`, transactional `outbox` -> NATS `WALLET`, `job_runs` + leader election (`jobs.Elector`), reconciliation & CSV statements on isolated `reports` pool, private `payment_assets` (`/v1/assets`) on Neon S3 |
| **transfer** | `cmd/transfer` | `:8083` HTTP, `:9083` mTLS internal | `transfer` (`transfer_app`, v5) | Asynchronous transfer sagas (`pending -> funds_held/in_review -> completed/compensating -> failed/reversed`), Redis velocity counters, risk screening, manual reviewer approvals (`audit_log`), outbox -> NATS `TRANSFER` |
| **notification** | `cmd/notification` | `:8084` HTTP | `notification` (`notification_app`, v1) | Idempotent JetStream consumer on `WALLET` & `TRANSFER`, deduplication, retry backoff, Postgres `dead_letters` + `-replay-dead-letters`, SMTP email delivery via Mailpit |
| **webhook** | `cmd/webhook` | `:8085` HTTP | `webhook` (`webhook_app`, v1) | Merchant `webhook_endpoints` CRUD + secret issuance, `WALLET`/`TRANSFER` JetStream fan-out into `webhook_deliveries`, SSRF-safe delivery client, HMAC-SHA256 `Standard Webhooks` signing, exponential backoff worker + manual replay |

---

## 3. Existing Ledger, Money & Infrastructure Conventions

1. **Integer Minor Units & Zero Floats:** Money amounts use `int64` minor units + 3-letter ISO 4217 currency strings (`internal/fx` for decimal scaling via `math/big`, `internal/wallet/Money`). Currently supported currencies in SQL migrations (`000002`, `000005`, `000007`) are `EUR`, `GBP`, `JPY`, `USD`. To satisfy Milestone 3's `INR` payment link and checkout requirements without modifying historical migrations, migration `000012` must seed `INR` system accounts (`settlement`, `holds`, `fx`, `fx_fees`) and `internal/fx` must add `INR` (`exponent = 2`) and `INR` reference rates in `devrates.json`.
2. **Append-Only Balanced Ledger:** PostgreSQL `DEFERRABLE INITIALLY DEFERRED` constraint triggers (`check_transaction_balanced`) verify at `COMMIT` that every `transactions` row has balanced `entries` (`sum(debit - credit) = 0` per currency). Triggers (`forbid_ledger_changes`) + `REVOKE UPDATE, DELETE ON transactions, entries FROM wallet_app` enforce immutability.
3. **API Route Convention:** All external API routes enter through `gateway` under `/v1/*` with structured JSON errors (`{"error":{"code","message","request_id","fields"}}`). Hosted checkout browser pages (`/checkout/{session_token}`, `/pay/{public_id}`) are public HTML routes served through `gateway` with tailored security headers (script-free CSP, `frame-ancestors 'none'`).
4. **Idempotency & Request Fingerprinting:** `internal/platform/idempotency` stores SHA-256 request fingerprints keyed by `(scope, key)` in Postgres with a Redis read-through cache and transactional `Run(ctx, key, fn)` execution.
5. **Reconciliation & Background Jobs:** `internal/platform/jobs` elects one leader via PostgreSQL session advisory locks over `DirectURL` (direct unpooled connection on Neon) and records every scheduled run in `job_runs`. `wallet.Store` maintains a separate `reports` bulkhead pool (`WALLET_DB_REPORT_CONNS`) for analytical queries and reconciliation.

---

## 4. Milestone 3 Ownership & Service Boundaries

Do **not** create duplicate wallet, merchant, customer, ledger, or webhook systems. Assign Milestone 3 responsibilities cleanly along existing service boundaries:

| Domain Capability | Owning Service & Package | Database & Migration | Notes |
|---|---|---|---|
| **Currency `INR` & External Clearing Accounts** | `wallet` (`internal/fx`, `internal/wallet`) | `wallet` (`000012_inr_and_checkout.up.sql`) | Adds `INR` system accounts + `provider_clearing` debit system accounts per supported currency so external provider settlements follow double-entry rules |
| **Payment Links, Checkout Sessions, Payments, State Audit & Provider Attempts** | `cmd/wallet` + `internal/checkout` (`internal/wallet` ledger helper) | `wallet` (`000012`, `000013`) | Shares the `wallet` PostgreSQL ACID transaction boundary so `payments` rows, double-entry `transactions`/`entries`, `payment_links`, `checkout_sessions`, `payment_state_events`, and `outbox` commit **atomically in one DB transaction** |
| **Provider Adapter Registry & Deterministic Sandbox Provider** | `internal/provider` + `internal/provider/sandbox` | Injected config (stateless adapters; attempts persisted in `wallet.provider_attempts`) | Normalized `PaymentProvider` interface (`CreateCheckoutSession`, `VerifyPayment`, `FetchPayment`, `VerifyWebhookSignature`, optional refund/capability metadata), timeout/retry policies, deterministic sandbox scenarios (`success`, `fail`, `pending`, delayed/duplicate callbacks, timeout simulation) |
| **Hosted Checkout HTML UI** | `internal/checkout` (server-rendered `html/template`, embedded templates), proxied by `gateway` | `wallet` (`checkout_sessions` via `token_hash`) | Lightweight zero-JS-framework HTML + CSRF-protected form POST, no raw card/CVV collection, method capability driven strictly by backend provider registry & session currency |
| **Merchant Analytics & Reporting Queries** | `internal/checkout` using `wallet` `reports` bulkhead pool (`WALLET_DB_REPORT_CONNS`) | `wallet` (`payments`, `payment_links`, `payment_state_events`) | SQL aggregations (`SUM`, `COUNT`, `GROUP BY status/currency/method`, date-range filtering, cursor pagination); no client-side aggregation or float math |
| **Receipt & Invoice Attachments** | Reuses `wallet.AssetService` (`payment_assets` + Neon S3 `payment-assets`) | `wallet.payment_assets` | Optional linkage `receipt_asset_id` / `invoice_asset_id` or `resource_id = payment_id` under `receipts/` and `invoices/` prefixes |
| **Payment Reconciliation & Background Expiration/Cleanup** | `internal/checkout` jobs on `wallet` `jobs.Elector` + `jobs.Runner` | `wallet.job_runs` | Scheduled expiration of overdue `payment_links` & `checkout_sessions`, stale `PROCESSING` payment cleanup/provider re-verification, and 4 financial reconciliation checks integrated into `wallet` reconciliation |
| **Inbound Provider Webhooks & Outbound Merchant Webhooks** | `cmd/webhook` + `internal/webhook` | `webhook` (`000002_provider_webhooks.up.sql`) | Verified `POST /v1/webhooks/providers/{provider}` endpoint -> `provider_webhook_events` deduplicated ingestion + retry/DLQ worker calling `wallet` idempotently over NATS queue-group RPC (`wallet.internal.provider_events.v1`) and mTLS HTTP internal route; extends `webhook.FanOut` to also consume `WALLET` stream payment & payment-link events |
| **Customer / Merchant Payment Notifications** | `cmd/notification` + `internal/notification` | `notification` | Extends `compose()` in `internal/notification/message.go` to handle `wallet.payment.succeeded.v1` and `wallet.payment.failed.v1` (reuses `auth` mTLS user email lookup and SMTP/Mailpit) |
| **Public Edge Routing, Auth & Rate Limiting** | `cmd/gateway` + `internal/gateway` | Redis rate buckets | Exposes `/v1/payment-links*`, `/v1/checkout/sessions*`, `/v1/payments*`, `/v1/webhooks/providers/{provider}`, `/checkout/*`, `/pay/*`, `/v1/analytics/payments*` with appropriate public IP vs private JWT rate limits and checkout CSP |

---

## 5. Architectural Risks & Mitigations

1. **PgBouncer Transaction Pooling vs Migrations & Advisory Locks:** All new migrations (`db/wallet/migrations/000012+`, `db/webhook/migrations/000002`) run exclusively via direct unpooled connection strings (`*_MIGRATION_DATABASE_URL`). Leader election for expiration/reconciliation jobs continues using `DirectURL`.
2. **Wallet Overspend Under Concurrency:** Wallet checkout execution locks payer and merchant accounts in deterministic UUID order (`LockInOrder`), validates sufficient balance and non-frozen status, and debits payer -> credits merchant inside one `READ COMMITTED` retrying ledger transaction.
3. **Provider Redirect Spoofing / Fake Success:** Browser return URLs (`/checkout/{token}/return`) never mark a payment `SUCCEEDED`; the backend explicitly calls `VerifyPayment` / processes verified signed provider webhooks before settling.
4. **Cross-Service Webhook Delivery Failure / Crash:** `provider_webhook_events` persists the verified raw payload and processing status in `webhook` DB before returning `200 OK`; if `wallet` is transiently unreachable over NATS RPC, `webhook` retries with exponential backoff and exposes dead-letter inspection + manual replay.
5. **Dual-Database Consistency vs Single-DB Atomicity:** Placing payment links, checkout sessions, payments, and ledger settlement inside `wallet` eliminates distributed two-phase commit issues for core money movement while preserving strict service isolation for `webhook` (`webhook_endpoints`, `webhook_deliveries`, `provider_webhook_events`) and `notification`.
