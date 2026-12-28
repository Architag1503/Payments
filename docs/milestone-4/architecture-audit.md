# Milestone 4: Architecture Audit & Integration Design

## 1. Current Microservice Architecture & Ownership

The repository contains six Go services compiled from one Go module:

| Service | Entry Point | Owns | Database |
|---|---|---|---|
| Gateway | `cmd/gateway` | Public HTTP routing, JWT auth (`authn.Verifier`), rate limiting (Redis), CSP/CORS, TLS edge | None |
| Auth | `cmd/auth` | Registration, Argon2id credentials, Ed25519 JWT signing, refresh tokens, `roles` (`reviewer`) | `auth` |
| Wallet | `cmd/wallet` | Double-entry ledger, FX, private assets, **Payment Links, Checkout Sessions, Payments, `provider_attempts`, Reconciliation** | `wallet` |
| Transfer | `cmd/transfer` | P2P transfers, Saga orchestrator, velocity risk engine, manual review, `audit_log` | `transfer` |
| Notification | `cmd/notification` | JetStream consumer (`TRANSFER` & `WALLET` streams), SMTP/Mailpit transactional emails | `notification` |
| Webhook | `cmd/webhook` | Outbound merchant webhooks (HMAC-SHA256) + inbound provider webhook verification/dedup/DLQ (`NATS RPC`) | `webhook` |

### Why Smart Routing Belongs in `wallet` (`internal/routing` invoked by `internal/checkout`)

1. `cmd/wallet` already owns `payments`, `payment_links`, `checkout_sessions`, `provider_attempts`, `outbox`, `job_runs`, `provider.Registry`, Redis (`rdb`), and `provider_clearing` double-entry ledger settlement.
2. Keeping routing inside a cohesive `internal/routing` package wired into `cmd/wallet` avoids extra gRPC/HTTP network hops and distributed-transaction hazards on the hot synchronous checkout path, while maintaining clean package separation (`internal/provider` -> `internal/routing` -> `internal/checkout`).
3. Admin/merchant routing HTTP APIs can be mounted directly on `wallet`'s authenticated mux behind `gateway`'s `/v1/` verifier + service-level RBAC (`admin`, `reviewer`, merchant tenant scoping).

---

## 2. Current Payment Execution Sequence vs Proposed Routing Sequence

### Current (Milestone 3)

```text
POST /v1/checkout/sessions/{id}/pay (method="sandbox_card")
  └─> checkout.executeProviderPayment
        ├─> registry.ResolveMethod(method, currency) -> picks single hardcoded mapping by method
        ├─> tx: insert payment (CREATED -> PROCESSING) + outbox PaymentCreated
        ├─> ExecuteWithPolicy (timeout=4s, max_attempts=2) -> single provider only
        └─> tx: insert provider_attempts -> SettleProviderCheckout / Pending / Fail
```

### Proposed (Milestone 4)

```mermaid
flowchart TD
    Req["PaySession (amount, currency, method, region, merchant_id)"] --> Policy["Resolve Routing Policy (Merchant+Method -> Merchant -> Platform -> Safe Default)"]
    Policy --> Load["Load Enabled Providers & Merchant Accounts"]
    Load --> Cap["Evaluate ProviderCapabilities (currency, method, region, min/max amount, env, active)"]
    Cap --> Circuit["Exclude OPEN Circuit Breakers & Exhausted HALF_OPEN / Rate Capacity"]
    Circuit --> Strategy["Run Strategy (priority | weighted | cost | success_rate | latency | health | hybrid)"]
    Strategy --> Select["Select Provider + Build Human-Readable Reason & Immutable Metrics Snapshot"]
    Select --> Persist["Tx: Create Payment + Persist Immutable routing_decisions Row"]
    Persist --> Exec["Execute Provider Attempt (provider-scoped idempotency key + attempt number)"]
    Exec --> Classify{"Classify Result / Error"}
    Classify -- "Confirmed SUCCEEDED / PENDING" --> UpdateMetrics["RecordAttempt + Health + Circuit Success + Settle/Await Webhook"]
    Classify -- "Pre-send or Retryable Non-Charge Failure" --> TripCircuit["Update Failure Metric & Circuit; Check Safe Failover"]
    TripCircuit -- "Safe Candidate Remaining" --> Exec
    TripCircuit -- "Exhausted" --> Fail["Transition Payment -> FAILED"]
    Classify -- "Ambiguous Timeout (OutcomeUnknownTimeout)" --> Ambiguous["Mark Attempt UNKNOWN; Hold Payment PROCESSING; Block Failover; Reconcile via VerifyPayment/Webhook"]
```

---

## 3. Database Ownership & Schema Plan (`db/wallet/migrations/000014_smart_routing.up.sql`)

All routing tables reside in the **`wallet`** database (`wallet_owner` migrates via direct unpooled DSN; `wallet_app` gets least-privilege runtime grants):

- `providers`: provider catalog, active flag, environment (`sandbox`/`production`), priority, capability columns (`supported_currencies`, `supported_methods`, `supported_regions`, `min_amount`, `max_amount`, `supports_refunds`, `supports_capture`, `supports_recurring`, `capacity_per_minute`), `circuit_config jsonb`.
- `provider_accounts`: merchant/platform provider account bindings (`external_account_ref`, `config_secret_ref` only — never raw API keys).
- `provider_fee_schedules`: explicit configured percentage (bps) + fixed integer minor-unit fee per `(provider_id, currency, payment_method, version)`.
- `routing_policies` & immutable `routing_policy_versions`: scoped (`platform_default`, `merchant`, `payment_method`, `currency`, `region`, `merchant_method`, `merchant_currency`) versioned strategy configs (`priority`, `weighted`, `cost`, `success_rate`, `latency`, `health`, `hybrid`).
- `routing_decisions` (`REVOKE UPDATE, DELETE`): immutable audit snapshot of eligible/ineligible providers, scores, strategy inputs, selected provider, and explanation.
- `payments` & `provider_attempts` extensions:
  - Relax `payments.payment_method` check to support extensible method names (`card`, `upi`, `bank_transfer`, `sandbox_card`, `sandbox_upi`, `paynest_wallet`).
  - Add `region`, `routing_decision_id`, `attempt_count` to `payments`.
  - Extend `provider_attempts` with `'unknown'` status, `routing_decision_id`, `provider_account_id`, `idempotency_key`, `request_fingerprint`, `error_classification`, `response_metadata`, `started_at`, `completed_at`.
- `provider_circuit_states` & immutable `circuit_breaker_events`: durable circuit state backing alongside Redis coordination.
- `provider_health_snapshots`: time-windowed (`5m`, `15m`, `1h`, `24h`, `7d`) aggregates separating infrastructure errors from customer declines and `sandbox` from `production`.
- `audit_log`: matching `internal/platform/audit` schema (`INSERT`, `SELECT` for `wallet_app`).

In `auth` DB (`db/auth/migrations/000004_admin_role.up.sql`):
- Extend `users.roles` constraint to `CHECK (roles <@ ARRAY['reviewer', 'admin'])`.

---

## 4. Provider Health, Circuit Breaker & Distributed Coordination

- **Passive Health Collection**: Metrics come exclusively from real `provider_attempts` and verified outcomes — never fabricated synthetic transactions. Customer declines (`customer_declined`) and client validation errors (`invalid_request`) are tracked separately and never trip circuit breakers.
- **Distributed State (Redis + PostgreSQL)**:
  - Each `wallet` replica reads fast cached circuit state & probe permits in Redis (atomic Lua script/key lease for `HALF_OPEN` probe budget across instances) with fail-safe PostgreSQL synchronization (`provider_circuit_states` + `circuit_breaker_events`).
  - If Redis is temporarily unreachable, local in-memory state + PostgreSQL `provider_circuit_states` maintains safety rather than crashing or opening floodgates.

---

## 5. Failure Handling & Safe Failover Invariants

1. **Pre-send / Retryable Non-Charge Failures** (`network_dial_error`, confirmed `service_unavailable`, confirmed non-charged `rate_limited`) -> safe to retry / fail over to next highest eligible candidate under the **same `payment_id`** using attempt-specific idempotency key `<payment_id>:<provider>:<attempt_number>`.
2. **Customer Declines** (`customer_declined`) -> terminal payment `FAILED` (`reason` recorded), **not** counted against provider infrastructure health, **not** failed over.
3. **Ambiguous Timeouts** (read timeout / EOF after request transmission where provider may have charged) -> attempt marked `unknown`, payment stays `PROCESSING` with `failure_code = 'ambiguous_outcome'`, failover **blocked**, resolved exclusively via `VerifyPayment`/`FetchPayment` or verified webhook.
4. **Background Reconciliation Worker**: Periodically probes unresolved `PROCESSING`/`unknown` payments using `VerifyPayment` / `FetchPayment` before allowing expiration or escalation.

---

## 6. Performance & Scalability Considerations

- Routing evaluation uses in-memory/short-TTL cached `ProviderMetricsSnapshot` & `CircuitState` maps (O(providers) microseconds per request) without scanning historical `provider_attempts` synchronously on checkout.
- Snapshots refresh periodically + asynchronously after payment attempts commit.
- Metrics labels avoid high-cardinality identifiers (`payment_id`, `merchant_id`), using bounded dimensions (`provider`, `method`, `currency`, `strategy`, `outcome`, `state`).
