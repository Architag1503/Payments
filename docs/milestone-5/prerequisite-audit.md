# Milestone 5: Prerequisite Audit (Milestones 1, 3, and 4 Verification)

**Repository:** `https://github.com/Architag1503/Payments`  
**Audit Date:** 2026-12-30  
**Branch:** `feature/milestone-4-smart-routing` (`d85b32c`) -> `feature/milestone-5-subscriptions`  

---

## 1. Executive Summary

All Milestone 1 (Neon PostgreSQL + Neon Object Storage + local Docker PostgreSQL configuration), Milestone 3 (Payment Links & Hosted Checkout), and Milestone 4 (Smart Payment Routing) components were audited directly against the source tree and live Neon infrastructure prior to starting Milestone 5 development.

**Verdict:** **READY TO PROCEED WITH ADDITIVE EXTENSION POINTS** — core infrastructure is intact and passing (`go test -short -count=1 ./...` pass, live `TestNeonIntegration` `PASS` in `61.13s`). Four well-defined schema/contract extension points were identified (see Section 5) so Milestone 5 strictly reuses `payments`, `routing`, double-entry ledger, transactional `outbox`, `webhook`, and `notification` rather than building parallel systems.

---

## 2. Milestone 1 Verification (Neon Integration & Local PostgreSQL)

Executed live `NEON_E2E=1 go test -v -count=1 ./internal/neone2e -run TestNeonIntegration` (`PASS`, `61.13s`) before making any Milestone 5 edits:

| Check | Result | Observed Evidence |
|---|---|---|
| Five isolated Neon DBs | PASS | `wallet` (`wallet_app`, v14), `auth` (`auth_app`, v4), `transfer` (`transfer_app`, v5), `notification` (`notification_app`, v1), `webhook` (`webhook_app`, v2); all `dirty=false` |
| Pooled & direct DSNs | PASS | Connected over TLS 1.3 via Neon `-pooler`; `jobs.Elector` acquired `pg_advisory_lock` via Neon unpooled direct endpoint |
| Least-privilege roles | PASS | Cross-DB connection `wallet_app -> auth` refused (`SQLSTATE 42501`); append-only denials verified across `entries`, `transactions`, `payment_state_events`, `provider_attempts`, `routing_decisions`, `routing_policy_versions`, `circuit_breaker_events`, `audit_log`; DDL denied (`CREATE TABLE` `SQLSTATE 42501`) |
| Neon Object Storage | PASS | Bucket `payment-assets`: upload, `HeadObject`, unauthorized block (`401`/`404`/direct S3 `403`), authorized download, presigned GET/PUT, cleanup verified |
| Toolchains & baseline tests | PASS | `sqlc v1.32.0`; `go test -short -count=1 ./...` passed across all packages |
| Local Docker PostgreSQL | PASS | Docker `postgres:17-alpine` (PG 17.12) running; all 5 DB services verified cleanly via `-migrate` and `-verify-db` under `DATABASE_PROVIDER=local` (`wallet` v14, `auth` v4, `transfer` v5, `notification` v1, `webhook` v2) |

---

## 3. Milestone 3 Verification (Payment Links & Hosted Checkout)

| Component | Status | Observed Location & Behavior |
|---|---|---|
| Payment state machine | Verified | [state.go](file:///a:/GolangProjects/Payments/payments/internal/checkout/state.go) (`CREATED`, `PENDING`, `PROCESSING`, `SUCCEEDED`, `FAILED`, `EXPIRED`, `CANCELLED`); terminal state immutability enforced in SQL & service code |
| Payment records & 1:1 settlement invariant | Verified | `db/wallet/migrations/000013_payment_links_checkout.up.sql`: `CHECK ((status = 'SUCCEEDED') = (internal_transaction_id IS NOT NULL))` |
| Provider adapter interface & Sandbox | Verified | [provider.go](file:///a:/GolangProjects/Payments/payments/internal/provider/provider.go) + [sandbox.go](file:///a:/GolangProjects/Payments/payments/internal/provider/sandbox/sandbox.go) |
| Provider attempt tracking | Verified | Append-only `provider_attempts` (`REVOKE UPDATE, DELETE ... FROM wallet_app`) populated via `provider.ExecuteWithPolicy` |
| Idempotency | Verified | [idempotency/store.go](file:///a:/GolangProjects/Payments/payments/internal/platform/idempotency/store.go) + Redis cache + Postgres persistence |
| Webhook signature verify & dedup | Verified | [provider_inbound.go](file:///a:/GolangProjects/Payments/payments/internal/webhook/provider_inbound.go), HMAC-SHA256 verification, `provider_webhook_events` (`UNIQUE (provider, provider_event_id)`), NATS RPC `wallet.internal.provider_events.v1` |
| Transactional outbox & JetStream | Verified | `wallet.outbox` + [outbox/relay.go](file:///a:/GolangProjects/Payments/payments/internal/platform/outbox/relay.go) + [walletevents/events.go](file:///a:/GolangProjects/Payments/payments/internal/wallet/walletevents/events.go) |
| Double-entry wallet & ledger settlement | Verified | [checkout_ledger.go](file:///a:/GolangProjects/Payments/payments/internal/wallet/checkout_ledger.go): `SettleWalletCheckout` (user wallet -> merchant wallet) & `SettleProviderCheckout` (`provider_clearing` -> merchant wallet) |
| Reconciliation | Verified | [reconcile.go](file:///a:/GolangProjects/Payments/payments/internal/wallet/reconcile.go): 8 invariant checks including `payment_ledger_mismatch`, `payment_non_succeeded_settled`, `stale_processing_payment` |

---

## 4. Milestone 4 Verification (Smart Payment Routing)

| Component | Status | Observed Location & Behavior |
|---|---|---|
| Provider registry | Verified | `provider.Registry` (`RegisterStrict`, `SetEnabled`, `ApplyCapabilityOverride`, `SetMerchantAccount`, `ListCapabilities`) |
| Provider capabilities | Verified | `ProviderCapabilities` already defines `SupportsRecurring`, `SupportsRefunds`, `SupportsCapture`, `SupportsAuthorization`, currencies, methods, regions, min/max amounts |
| Routing engine & strategies | Verified | [engine.go](file:///a:/GolangProjects/Payments/payments/internal/routing/engine.go): 7 strategies (`priority`, `weighted`, `cost`, `success_rate`, `latency`, `health`, `hybrid`), policy precedence & versioned history |
| Circuit breakers & failover | Verified | [circuit.go](file:///a:/GolangProjects/Payments/payments/internal/routing/circuit.go) (`CLOSED`/`OPEN`/`HALF_OPEN` with Redis coordination + PG state) & [routed.go](file:///a:/GolangProjects/Payments/payments/internal/checkout/routed.go) |
| Ambiguous outcome protection | Verified | `OutcomeUnknownTimeout` holds payment in `PROCESSING` (`failure_code = 'ambiguous_outcome'`), blocks blind failover, resolves via `VerifyPayment`/`FetchPayment` or verified webhook |
| Passive health monitoring | Verified | `MetricsTracker` + `provider_health_snapshots` (`5m`..`7d`) separating customer declines from infrastructure failures |

---

## 5. Required Extension Points Identified (Non-Blocking Gaps for Milestone 5 Scope)

Rather than duplicating payment or ledger pipelines, Milestone 5 addresses these four exact gaps additively:

1. **Nullable Link/Session Columns on `payments` + Subscription Foreign Keys (`wallet` `000015`)**:
   - **Finding**: In `000013_payment_links_checkout.up.sql`, `payments.payment_link_id` and `payments.checkout_session_id` are `NOT NULL`, assuming every payment comes from a one-time checkout link/session.
   - **Resolution**: Alter `payments` cleanly in `000015` to drop `NOT NULL` on those two columns, add nullable `subscription_id`, `billing_cycle_id`, `invoice_id`, `payment_authorization_id`, enforce `CHECK (checkout_session_id IS NOT NULL OR (subscription_id IS NOT NULL AND billing_cycle_id IS NOT NULL AND invoice_id IS NOT NULL))`, and add `UNIQUE (billing_cycle_id) WHERE billing_cycle_id IS NOT NULL AND status IN ('CREATED', 'PENDING', 'PROCESSING', 'SUCCEEDED')`.
2. **Checkout Settlement Hook for Subscription Payments**:
   - **Finding**: [routed.go](file:///a:/GolangProjects/Payments/payments/internal/checkout/routed.go) and [service.go](file:///a:/GolangProjects/Payments/payments/internal/checkout/service.go) (`settleProviderPaymentTx`, `failPaymentTx`) unconditionally lock `payment_links` & `checkout_sessions`.
   - **Resolution**: Support recurring collection execution via `checkout.Service` (or shared `ExecuteSubscriptionCharge`) that runs `routing.SelectProviders`, creates `payments` (`billing_cycle_id` linked), executes `ExecuteWithPolicy` with circuit/failover/ambiguous guards, settles ledger via `SettleProviderCheckout` / `SettleWalletCheckout`, and invokes subscription invoice/cycle settlement atomically inside the same `pgx.Tx` both synchronously and inside `VerifyPayment` / `HandleProviderEvent` (webhooks)!
3. **Recurring Capability Filtering & Mandate Verification**:
   - **Finding**: `provider.EligibilityCheck` (`internal/provider/provider.go`) does not check `SupportsRecurring` when `RequiresRecurring == true`, and `sandbox/presets.go` sets `SupportsRecurring: false` across all presets (`sandbox_a`, `sandbox_b`, `sandbox_c`, `sandbox`).
   - **Resolution**: Add `RequiresRecurring bool` to `provider.EligibilityCheck` & `routing.RoutingRequest`, enforce `if req.RequiresRecurring && !c.SupportsRecurring { return ErrRecurringNotSupported }`, enable `SupportsRecurring: true` on `sandbox_a`, `sandbox_b`, and `sandbox` (leaving `sandbox_c` `SupportsRecurring: false` to demonstrate eligibility filtering), and pass recurring mandate references / scenarios cleanly.
4. **Subscription Outbox Events & Notification/Webhook Wiring**:
   - **Finding**: `walletevents`, `webhook.EventTypes`, `webhook.FanOut`, and `notification.compose` only decode `transfer.*`, `wallet.payment_link.*`, and `wallet.payment.*`.
   - **Resolution**: Add `wallet.subscription.*`, `wallet.invoice.*`, `wallet.billing_cycle.*`, `wallet.payment.retry_scheduled.v1`, and `wallet.payment.recovered.v1` across `walletevents`, `webhook`, and `notification` (plus `cmd/notification/main.go` consumer filter subjects) so email notifications and merchant webhooks deliver idempotently over NATS JetStream.

---

## 6. Boundaries Confirmed

- Do **not** start Milestone 2 (full Next.js frontend) or Milestone 6.
- Do **not** rewrite historical migrations (`db/wallet` `000001`..`000014`, `db/auth` `000001`..`000004`, etc.).
- Preserve all six existing Go services and their existing contracts.
