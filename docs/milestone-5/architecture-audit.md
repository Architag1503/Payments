# Milestone 5: Architecture & Service Ownership Audit

**Audit Date:** 2026-12-30  
**Target Service:** `cmd/wallet` (with event consumers in `cmd/notification` and `cmd/webhook`, and public routing via `cmd/gateway`)  

---

## 1. Existing Six-Service Architecture Audit

| Service | Binary | Owned Database | Current Responsibility | Milestone 5 Role |
|---|---|---|---|---|
| **Gateway** | `cmd/gateway` | None | Edge HTTP proxy, Ed25519 JWT `authn.Verifier`, Redis IP/user rate limits, security headers | Route `/v1/subscription-plans`, `/v1/subscriptions`, `/v1/invoices`, `/v1/billing/*`, `/v1/admin/billing/*`, `/v1/payment-authorizations` to `wallet` |
| **Auth** | `cmd/auth` | `auth` (v4) | Users, Argon2id credentials, Ed25519 JWTs with `roles` (`reviewer`, `admin`), `/internal/users` email lookup over mTLS | Unchanged; supplies JWT auth (`admin`/`reviewer`/owner) and customer email resolution to `notification` |
| **Wallet** | `cmd/wallet` | `wallet` (v14) | Double-entry ledger, FX, private assets, Payment Links, Checkout Sessions, Payments, Smart Routing (`internal/routing`), `outbox`, `job_runs`, `jobs.Elector`, NATS RPC listener | **Owns Subscription & Recurring Billing module (`internal/subscription`)** inside existing ACID & routing boundaries |
| **Transfer** | `cmd/transfer` | `transfer` (v5) | P2P transfers, Saga orchestrator, velocity risk engine | Unchanged |
| **Notification** | `cmd/notification` | `notification` (v1) | Durable JetStream consumer (`WALLET` & `TRANSFER`), idempotent `notifications` PK dedup, SMTP/Mailpit, dead-letter replay | Extend `compose()` and JetStream `FilterSubjects` for subscription, invoice, retry & recovery emails |
| **Webhook** | `cmd/webhook` | `webhook` (v2) | Outbound merchant webhooks (HMAC-SHA256) + inbound PSP webhooks (`POST /v1/webhooks/providers/{provider}`) -> NATS RPC (`wallet.internal.provider_events.v1`) | Add subscription/invoice events to `EventTypes` + `FanOut.ConsumeWallet`; inbound PSP webhooks continue settling subscription payments seamlessly |

---

## 2. Subscription Service Ownership Justification

### Decision: Extend `cmd/wallet` via `internal/subscription` (Do NOT Create a 7th Microservice or 6th DB)

Creating a standalone `cmd/subscription` microservice with its own database would **break atomic single-DB ACID invariants** at the exact boundary where recurring billing correctness matters most:

1. Creating/locking a canonical `billing_cycle`, allocating an `invoice`, creating the logical `payments` row, writing an atomic double-entry ledger settlement (`SettleWalletCheckout` or `SettleProviderCheckout`), settling `invoices`, advancing `subscriptions`, and appending `outbox` events all require transactional consistency in `wallet`.
2. Separating them into a separate DB would force 2-phase commits or fragile saga compensation during every webhook settlement, crash recovery, and ambiguous timeout reconciliation.
3. Keeping `internal/subscription` as a cleanly encapsulated Go package inside `cmd/wallet` reuses `wallet`'s existing pools (`pool` + `reports` read bulkhead), `Redis` client, `provider.Registry`, `routing.Service`, `checkout.Service`, `jobs.Elector` advisory-lock coordination, `jobs.Runner`, `outbox.Relay`, and mTLS internal/prometheus/OTLP plumbing.

---

## 3. Database Ownership & Constraints (`db/wallet/migrations/000015_subscriptions_recurring_billing.up.sql`)

All subscription entities reside in `wallet` (`wallet_owner` applies migrations over direct DSN; `wallet_app` gets strict least-privilege DML):

- **Plans & Immutable Pricing**: `subscription_plans`, `subscription_prices` (versioned snapshots; editing a plan's price mints a new price version rather than mutating active subscriptions silently unless migrated via explicit policy).
- **Recurring Payment Authorizations**: `payment_authorizations` (`recurring_authorized boolean`, `provider_token_ref`, `wallet_id`, `status`; never stores card numbers/CVVs/raw provider secrets).
- **Subscriptions & History**: `subscriptions`, `subscription_events` (append-only: `REVOKE UPDATE, DELETE ... FROM wallet_app`).
- **Durable Billing Coordination**: `billing_cycles` (`UNIQUE (subscription_id, period_start, period_end, billing_type)` & `UNIQUE (subscription_id, cycle_key)`), `billing_jobs` (`lease_owner`, `lease_expires_at`, `fencing_token`, `FOR UPDATE SKIP LOCKED`), `retry_policies`, `billing_attempts`.
- **Immutable Invoices**: `invoice_sequences` (concurrency-safe per-merchant sequence), `invoices` (`UNIQUE (merchant_id, invoice_number)`, `UNIQUE (billing_cycle_id)`), `invoice_line_items` (`REVOKE UPDATE, DELETE ... FROM wallet_app`), plus DB trigger rejecting mutation of financial totals/line-item fields on issued/settled invoices.
- **Reused Payments & Ledger Extensions**: nullable `payment_link_id` / `checkout_session_id` + FKs `subscription_id`, `billing_cycle_id`, `invoice_id`, `payment_authorization_id` + `payments_cycle_active_or_succeeded_idx` preventing concurrent or duplicate collections per cycle.

---

## 4. Billing Scheduler & Worker Architecture

1. **Multi-Instance Coordination (Defense in Depth)**:
   - Scheduler discovery (`DiscoverDueSubscriptions`) inserts/upserts canonical `(subscription_id, period_start, period_end, billing_type)` records idempotently using PostgreSQL `ON CONFLICT DO NOTHING` (safe even when multiple schedulers or leaders overlap).
   - Worker claiming (`ClaimNextDueJob`) uses `UPDATE ... FROM (SELECT id FROM billing_jobs WHERE status IN ('QUEUED', 'WAITING_RETRY') AND available_at <= now() ORDER BY available_at, id FOR UPDATE SKIP LOCKED LIMIT $batch)` incrementing `fencing_token = fencing_token + 1`, setting `lease_owner`, `lease_expires_at = now() + $lease_ttl`, `status = 'CLAIMED'`.
   - Separate lease-recovery sweep (`RecoverExpiredLeases`) reclaims jobs whose `lease_expires_at < now()` safely **without** generating duplicate payments or invoices because state transitions verify the fencing token AND inspect existing `billing_cycles.invoice_id` / `billing_cycles.payment_id` / unresolved `PROCESSING`/`UNKNOWN` payment status first.
2. **No Long DB Locks During External Provider I/O**:
   - **Tx 1 (Prepare)**: Claim/verify fencing token -> create or reuse canonical `invoice` (in `OPEN` state) + initialize logical `payments` (`CREATED -> PROCESSING`) + record `routing_decision` (for external methods). Commit and close tx!
   - **Step 2 (External I/O)**: Dispatch provider charge via `provider.Registry` & `ExecuteWithPolicy` or atomic `wallet.SettleWalletCheckout`. Never holds `pgx.Tx` during PSP network calls.
   - **Tx 3 (Finalize with Fencing & Status Guards)**: Re-check `billing_jobs` / `payments` row -> record `provider_attempts` + `billing_attempts` -> settle invoice (`PAID`) + advance `subscription` period on `SUCCEEDED`, schedule `Retry` / `PAST_DUE` on retryable decline/error, OR hold `AMBIGUOUS_PENDING` (`payment.status='PROCESSING'`, `failure_code='ambiguous_outcome'`) and block retry until `VerifyPayment`/webhook resolves outcome.

---

## 5. Payment Orchestration & Smart Routing Integration

- Subscription charges call **both** Milestone 4 `routing.Service` (`SelectProviders` with `RequiresRecurring: true`, `PolicyConfig`, `CircuitManager`, `MetricsTracker`) **and** Milestone 3 `checkout.Service` (`HandleProviderEvent`, `VerifyPayment`, `SettleProviderCheckout`, `SettleWalletCheckout`).
- **One-Time vs Recurring Authorization Guard**:
  - `paynest_wallet` auto-debit requires an active `payment_authorizations` row with `recurring_authorized = true` and matching `customer_id` owning `wallet_id`.
  - External PSP recurring charges require an active `payment_authorizations` row with `recurring_authorized = true`, non-empty `provider_token_ref`, and capability check `Capabilities.SupportsRecurring == true`.

---

## 6. Event Flow, Retries, Dunning & Notifications

```text
State Mutation Tx (subscriptions / billing_cycles / invoices / payments)
   ├─> wallet.outbox (atomic commit)
   │      └─> Outbox Relay -> NATS JetStream WALLET stream
   │             ├─> cmd/notification -> Email (Mailpit / SMTP) via auth lookup + idempotent PK insert
   │             └─> cmd/webhook -> HMAC-SHA256 merchant webhook deliveries
   └─> External PSP Async Callback -> POST /v1/webhooks/providers/{provider}
          └─> webhook HMAC verify + dedup -> NATS RPC (wallet.internal.provider_events.v1)
                 └─> checkout.HandleProviderEvent -> settles Payment + Ledger + Invoice + BillingCycle + Subscription!
```

---

## 7. Failure Recovery Summary

- **Crash before invoice**: Billing cycle remains `PENDING` and job stays recoverable (`QUEUED` / expired lease); recovery creates the canonical invoice once.
- **Crash after invoice, before payment**: Recovery inspects `billing_cycles.invoice_id IS NOT NULL` and reuses that exact invoice rather than minting a second invoice number.
- **Crash / network timeout during provider charge (`UNKNOWN`)**: Payment holds in `PROCESSING`, `payments_cycle_active_or_succeeded_idx` blocks any duplicate charge, billing cycle moves to `AMBIGUOUS_PENDING`, and reconciler verifies upstream via `VerifyPayment`/`FetchPayment` or signed webhook before advancing or retrying.
- **Crash after payment succeeds**: `payments` & `billing_cycles` / `invoices` commit together; if a delayed stale worker holds an old `fencing_token` or retries an already-settled cycle, fencing check & `payments_cycle_active_or_succeeded_idx` / `invoices.status = 'PAID'` guarantee zero duplicate debits.
- **Extended scheduler downtime**: `DiscoverDueSubscriptions` scans `next_billing_at <= now` in bounded batches, honoring configured catch-up policy (`charge_single_catchup`, `skip_missed`, `charge_all_missed`) and logging an explicit `subscription_events` audit entry for every recovery action.
