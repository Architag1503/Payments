# Milestone 4: Prerequisite Audit (Milestones 1 & 3 Verification)

**Repository:** `https://github.com/Architag1503/Payments`  
**Audit Date:** 2026-12-28  
**Branch Base:** `feature/milestone-3-payment-links-checkout` (`b1fe6d1`) -> `feature/milestone-4-smart-routing`  

---

## 1. Executive Summary

All Milestone 1 (Neon PostgreSQL + Neon Object Storage + local Docker PostgreSQL) and Milestone 3 (Payment Links & Hosted Checkout) prerequisites were directly verified against running local Docker services, live Neon infrastructure (`production` branch), and the Go source tree before beginning Milestone 4 implementation.

**Status:** **READY FOR MILESTONE 4** (zero blocking prerequisite gaps). Identified extension points (capability metadata, multi-provider registry lookup, `provider_attempts` outcome extensions, `audit_log` & `admin` role for platform routing APIs) are planned cleanly as additive Milestone 4 migrations and interfaces.

---

## 2. Milestone 1 Verification (Neon + Local PostgreSQL)

Verified live via `NEON_E2E=1 go test -v -count=1 ./internal/neone2e -run TestNeonIntegration` (`PASS`, `61.971s`) and `docker compose ps`:

| Check | Result | Observed Evidence |
|---|---|---|
| Five isolated Neon DBs | PASS | `wallet` (`wallet_app`), `auth` (`auth_app`), `transfer` (`transfer_app`), `notification` (`notification_app`), `webhook` (`webhook_app`) |
| TLS & pooled/direct DSNs | PASS | All 5 DBs connected over TLS 1.3 (`ssl=true(TLS 1.3)`, `recovery=false`); `jobs.Elector` acquired `pg_advisory_lock` via Neon direct unpooled endpoint |
| Current schema versions | PASS | `wallet` v13, `auth` v3, `transfer` v5, `notification` v1, `webhook` v2 (`dirty=false`) |
| Least-privilege boundaries | PASS | Cross-DB connection `wallet_app -> auth` refused (`SQLSTATE 42501`); append-only tables (`entries`, `transactions`, `payment_state_events`, `provider_attempts`) deny `UPDATE`/`DELETE` (`SQLSTATE 42501`) |
| Local Docker Stack | PASS | `docker compose ps`: `auth`, `gateway`, `wallet`, `transfer`, `notification`, `webhook`, `postgres` (PG 17), `redis` (Redis 8), `nats` (NATS 2.11), `mailpit` all healthy |
| Private Object Storage | PASS | Bucket `payment-assets`: upload, head, unauthorized block (`401`/`404`/direct S3 `403`), backend download, presigned GET/PUT, cleanup verified |

---

## 3. Milestone 3 Verification (Payment Links & Hosted Checkout)

Verified by direct source inspection across `internal/provider`, `internal/checkout`, `internal/wallet`, `internal/webhook`, `internal/gateway`, and `db/`:

| Prerequisite Component | Status | Observed Location & Behavior | Milestone 4 Note / Gap to Address |
|---|---|---|---|
| Payment Creation & State Machine | Exists | [state.go](file:///a:/GolangProjects/Payments/payments/internal/checkout/state.go) (`CREATED`, `PENDING`, `PROCESSING`, `SUCCEEDED`, `FAILED`, `EXPIRED`, `CANCELLED`); terminal states cannot be overwritten | Extend `provider_attempts` for `'unknown'` ambiguous outcomes while keeping payment safely in `PROCESSING` until verified |
| Payment Records & Constraints | Exists | `db/wallet/migrations/000013_payment_links_checkout.up.sql`: `payment_links`, `checkout_sessions`, `payments` (`(status = 'SUCCEEDED') = (internal_transaction_id IS NOT NULL)`) | Relax strict 3-value `payment_method` check to allow extensible methods (`card`, `upi`, `sandbox_card`, `sandbox_upi`, etc.) and add `routing_decision_id`, `region` |
| Provider Adapter Interface | Exists | [provider.go](file:///a:/GolangProjects/Payments/payments/internal/provider/provider.go): `PaymentProvider` (`Name`, `SupportedMethods`, `SupportedCurrencies`, `CreateCheckoutSession`, `VerifyPayment`, `FetchPayment`, `VerifyWebhookSignature`, `RefundPayment`) | Extend with rich `ProviderCapabilities` (regions, amount limits, environment, refund/capture/recurring, restrictions) and multi-provider resolution in `Registry` |
| Deterministic Sandbox Adapter | Exists | [sandbox.go](file:///a:/GolangProjects/Payments/payments/internal/provider/sandbox/sandbox.go): `success`, `fail`, `pending`, `timeout`, webhook HMAC signing/verification | Generalize `sandbox.Config` (`Name`, custom fault scenarios, `ambiguous_timeout`, `unavailable`, `rate_limited`, `pre_send_failure`, `recover_after`) to run multi-provider Sandbox A/B/C simulations |
| Provider Attempt Tracking | Exists | `provider_attempts` table (`REVOKE UPDATE, DELETE ... FROM wallet_app`); populated via `provider.ExecuteWithPolicy` | Add `routing_decision_id`, `provider_account_id`, `error_classification`, `idempotency_key`, `request_fingerprint`, `response_metadata`, `started_at`, `completed_at`, and allow status `'unknown'` |
| Idempotency & Concurrency | Exists | [idempotency/store.go](file:///a:/GolangProjects/Payments/payments/internal/platform/idempotency/store.go) + Redis cache + `payments_session_succeeded_idx` + `LockCheckoutSession` | Derive provider-scoped attempt idempotency keys (`paymentID:providerCode:attemptNo`) so failover never reuses incompatible keys |
| Webhook Security & Dedup | Exists | [provider_inbound.go](file:///a:/GolangProjects/Payments/payments/internal/webhook/provider_inbound.go) + `provider_webhook_events` (`UNIQUE (provider, provider_event_id)`) + NATS RPC `wallet.internal.provider_events.v1` | Ensure `webhook` service registers all configured provider adapters so signatures verify across every routed provider |
| Wallet & Ledger Settlement | Exists | [checkout_ledger.go](file:///a:/GolangProjects/Payments/payments/internal/wallet/checkout_ledger.go): `SettleWalletCheckout`, `SettleProviderCheckout` (`provider_clearing` -> merchant wallet) | Preserved untouched; routing engine selects PSPs before `SettleProviderCheckout` executes |
| Transactional Outbox & Reconciliation | Exists | `wallet.outbox` + [reconcile.go](file:///a:/GolangProjects/Payments/payments/internal/wallet/reconcile.go) (`8` checks including `payment_ledger_mismatch`, `stale_processing_payment`) | Preserved untouched; background worker + reconciliation continue catching stale/mismatched payments |
| Role-Based Admin Controls | Partial | `db/auth/migrations/000003_roles.up.sql` currently permits only `ARRAY['reviewer']`; `wallet` DB lacks `audit_log` | Add additive `db/auth/migrations/000004_admin_role` (`'admin'`) and `audit_log` table in `wallet` `000014_smart_routing` |

---

## 4. Non-Goals / Boundaries Confirmed

- Do **not** implement the full Next.js merchant dashboard (Milestone 2 remains deferred).
- Do **not** create an unnecessary separate microservice if `wallet` (`internal/checkout`) already owns checkout payment orchestration.
- Preserve existing Gateway `/v1/...` prefix conventions.
