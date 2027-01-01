# Milestone 4: Smart Payment Routing Architecture

## 1. Architectural Overview

Paynest implements Smart Payment Routing directly inside the **`wallet`** microservice (`cmd/wallet` -> `internal/routing` -> `internal/checkout`), backed by `internal/provider` adapters, PostgreSQL (`wallet` database), Redis (distributed circuit-breaker state and rate-limiting cache), NATS (`wallet.internal.provider_events.v1`), and the API Gateway (`cmd/gateway` -> `internal/gateway`).

### Design Rationale
- **Co-located Orchestration:** `cmd/wallet` already owns `payment_links`, `checkout_sessions`, `payments`, `provider_attempts`, `outbox`, `job_runs`, `provider_clearing` double-entry ledger settlement, and the `reports` bulkhead pool. Embedding `internal/routing` inside `wallet` avoids extra synchronous gRPC hops and distributed transaction risks on the hot checkout path while preserving strict package boundaries.
- **Single Financial Authority:** The routing engine **never** debits customer wallets or posts ledger entries. It selects and explains provider choices; `internal/checkout` and `internal/wallet` remain the sole financial state and ledger authority.

---

## 2. Overall Routing Architecture

```mermaid
flowchart TB
    Client["Customer / Merchant / Admin Client"]
    GW["API Gateway (:8080)\nEd25519 JWT Auth + Rate Limiter + Security Headers"]

    subgraph WalletService["Wallet & Checkout Service (:8081 / :9081 / :9091)"]
        API_CHK["Checkout HTTP API\n/v1/payment-links, /v1/checkout/*, /v1/payments/*"]
        API_RT["Routing Admin & Policy API\n/v1/providers/*, /v1/routing/*"]
        CHK["Checkout Service\n(State Machine + Idempotency + Failover Loop)"]
        RT["Smart Routing Service\n(Engine + 7 Strategies + Decision Audit)"]
        CB["Circuit Manager\n(CLOSED / OPEN / HALF_OPEN)"]
        MT["Metrics Tracker\n(Rolling Memory + Scoped Stats + RPM)"]
        LEDGER["Double-Entry Wallet Ledger\n(provider_clearing -> Merchant Wallet)"]
        JOBS["Leader-Elected Jobs\n(Reconcile · Expire · Ambiguous Probe · Snapshot Refresh)"]
    end

    subgraph Providers["Provider Registry (internal/provider)"]
        SBXA["sandbox_a (Priority 1)"]
        SBXB["sandbox_b (Priority 2)"]
        SBXC["sandbox_c (Priority 3, Global Cards)"]
        SBXP["sandbox (Priority 5, M3 Compat)"]
    end

    subgraph WebhookService["Webhook Service (:8085)"]
        WH_IN["Inbound Webhook Verifier\n(/v1/webhooks/providers/{provider})"]
        WH_W["Provider Webhook Worker + DLQ"]
    end

    subgraph Infra["Shared Infrastructure"]
        PG[("wallet DB (Postgres 17/18)\nproviders, policies, decisions, attempts")]
        REDIS[("Redis 8\nDistributed Circuit State & Half-Open Leases")]
        NATS[("NATS / JetStream\nRPC + Outbox Events")]
    end

    Client --> GW
    GW --> API_CHK
    GW --> API_RT
    API_CHK --> CHK
    API_RT --> RT
    CHK --> RT
    RT --> CB
    RT --> MT
    CHK --> CB
    CHK --> Providers
    CHK --> LEDGER --> PG
    RT --> PG
    CB <--> REDIS
    CB --> PG
    JOBS --> PG
    JOBS --> CHK
    WH_IN --> WH_W
    WH_W -- "NATS RPC\nwallet.internal.provider_events.v1" --> CHK
    CHK --> NATS
```

---

## 3. Component Responsibilities

| Component | Package / Entrypoint | Responsibility |
|---|---|---|
| API Gateway | `internal/gateway` | JWT validation, IP/user rate limits, CSP/CORS, proxies `/v1/providers*`, `/v1/routing*`, `/v1/payments/{id}/routing` to `wallet` |
| Provider Contract & Registry | `internal/provider` | `PaymentProvider` interface, `ProviderCapabilities`, strict registry, error/outcome classification, bounded exponential backoff with jitter, secret redaction |
| Deterministic Sandboxes | `internal/provider/sandbox` | Configurable multi-provider sandboxes (`sandbox_a`, `sandbox_b`, `sandbox_c`, `sandbox`), scripted fault injection, HMAC-SHA256 webhooks |
| Routing Engine & Strategies | `internal/routing` | 12-stage selection pipeline, 7 strategies, policy scope precedence, immutable `routing_decisions` & `routing_policy_versions`, circuit breakers, rolling metrics |
| Payment Execution & Failover | `internal/checkout` | Atomic session locking, provider-scoped idempotency keys, safe failover loop, ambiguous timeout hold, `VerifyPayment` & webhook settlement |
| Webhook Receiver & Dispatcher | `internal/webhook` | Multi-provider HMAC signature verification, deduplication (`provider_webhook_events`), retries, DLQ, NATS RPC dispatch |
| Ledger & Reconciliation | `internal/wallet` | `SettleProviderCheckout` (`provider_clearing` -> merchant wallet), 8-check `RepeatableRead` reconciliation job |
