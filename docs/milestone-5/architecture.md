# Milestone 5: Subscription & Recurring Billing Architecture

## 1. End-to-End Component Architecture

```mermaid
flowchart TB
    Client["Merchant / Customer / Admin API Clients"] -->|HTTPS / REST + Ed25519 JWT| GW["cmd/gateway (:8080)"]
    PSP["External PSPs (Sandbox A / B / C)"] -->|Signed Webhooks| WH["cmd/webhook (:8085)"]
    GW -->|/v1/subscription-plans, /subscriptions, /invoices, /billing, /admin/billing| WAL["cmd/wallet (:8081)"]

    subgraph WalletService["cmd/wallet Process"]
        direction TB
        SUB["internal/subscription<br/>Plans, Lifecycle, Calendar, Invoices, Retries, Dunning"]
        SCHED["Durable Scheduler & Worker Pool<br/>(PG Advisory Lock + FOR UPDATE SKIP LOCKED + Leases + Fencing)"]
        CHK["internal/checkout<br/>Payment Lifecycle, VerifyPayment, HandleProviderEvent"]
        RTR["internal/routing<br/>7 Strategies, Capabilities (RequiresRecurring), Circuit Breakers"]
        PROV["internal/provider<br/>Registry + Sandbox A / B / Primary"]
        LED["internal/wallet<br/>Double-Entry Ledger (wallet / provider_clearing) + Reconciliation"]
        OUT["platform/outbox<br/>Transactional Outbox"]
        SUB --> SCHED
        SCHED --> SUB
        SUB --> CHK
        SUB --> RTR
        RTR --> PROV
        SUB --> LED
        CHK --> LED
        SUB --> OUT
    end

    WH -->|NATS RPC wallet.internal.provider_events.v1| CHK
    OUT -->|NATS WALLET Stream| NOTIF["cmd/notification (:8084) -> Mailpit SMTP"]
    OUT -->|NATS WALLET Stream| WH
    WalletService <-->|ACID Transactions + Row Locks| PG[("PostgreSQL (wallet DB)")]
    RTR <-->|Shared Circuit Breakers & Rate Limits| REDIS[("Redis")]
```

---

## 2. Subscription Lifecycle State Machine

```mermaid
stateDiagram-v2
    [*] --> INCOMPLETE : Create subscription (pending initial payment)
    [*] --> TRIALING : Create subscription with trial_days > 0
    [*] --> ACTIVE : Initial payment / immediate trial-free activation

    INCOMPLETE --> ACTIVE : Initial invoice settled
    INCOMPLETE --> CANCELLED : Merchant/customer cancel or setup timeout
    INCOMPLETE --> EXPIRED : Initial auth/payment window expired

    TRIALING --> ACTIVE : Trial ended & conversion payment succeeded
    TRIALING --> PAST_DUE : Trial conversion payment failed (retries queued)
    TRIALING --> PAUSED : Merchant/customer paused subscription
    TRIALING --> CANCELLED : Immediate cancel / period-end cancel completed

    ACTIVE --> ACTIVE : Renewal succeeded (period advances)
    ACTIVE --> PAST_DUE : Renewal failed (dunning & retries active)
    ACTIVE --> PAUSED : Paused subscription
    ACTIVE --> CANCELLED : Cancelled immediately or at period end

    PAST_DUE --> ACTIVE : Retry / webhook / verify recovered payment
    PAST_DUE --> UNPAID : Retry exhaustion (final_action = mark_unpaid)
    PAST_DUE --> CANCELLED : Retry exhaustion (final_action = cancel) or explicit cancel
    PAST_DUE --> EXPIRED : Retry exhaustion (final_action = expire)
    PAST_DUE --> PAUSED : Manual pause during dunning

    PAUSED --> ACTIVE : Resume subscription (calendar period realigned)
    PAUSED --> CANCELLED : Cancel paused subscription

    UNPAID --> ACTIVE : Manual / late payment settled on open invoice
    UNPAID --> CANCELLED : Cancel unpaid subscription

    CANCELLED --> [*]
    EXPIRED --> [*]
```

---

## 3. Billing Scheduler & Crash-Safe Execution Sequence

```mermaid
sequenceDiagram
    autonumber
    participant Clock as Testable Clock / Timer
    participant Sched as Scheduler (Leader / Discovery)
    participant DB as PostgreSQL (wallet)
    participant Worker as Billing Worker (Lease + Fence)
    participant Router as Smart Routing Engine
    participant PSP as Provider Adapter / Wallet Ledger

    Clock->>Sched: Tick / Manual Trigger
    Sched->>DB: Find due subscriptions (status IN TRIALING/ACTIVE/PAST_DUE AND next_billing_at <= now)
    Sched->>DB: INSERT billing_cycles ON CONFLICT (subscription_id, period_start, period_end, billing_type) DO NOTHING
    Sched->>DB: INSERT billing_jobs (status='QUEUED') ON CONFLICT (billing_cycle_id) DO NOTHING

    Worker->>DB: Claim job via FOR UPDATE SKIP LOCKED (lease_owner, lease_expires_at, fencing_token++)
    Worker->>DB: Tx1: Check fencing_token & existing invoice_id -> Generate immutable Invoice + logical Payment (PROCESSING) + RoutingDecision
    alt Paynest Wallet (recurring_authorized=true)
        Worker->>DB: Debit customer wallet / Credit merchant wallet -> Settle invoice PAID & advance period
    else External Recurring PSP
        Worker->>Router: SelectProviders (RequiresRecurring=true)
        Worker->>PSP: CreateCheckoutSession (attempt idempotency = cycleID:provider:attempt)
        PSP-->>Worker: SUCCEEDED | FAILED | PENDING | UNKNOWN_TIMEOUT
        Worker->>DB: Tx3: Verify fencing_token -> Record attempt; settle PAID or schedule retry or hold AMBIGUOUS_PENDING
    end
```

---

## 4. Ambiguous Payment Outcome & Crash Recovery Guarantees

- **Canonical Identity**: Every billing cycle is uniquely keyed by `(subscription_id, period_start, period_end, billing_type)`.
- **One In-Flight / Settled Payment per Cycle**: Partial unique index `payments_cycle_active_or_succeeded_idx` rejects concurrent or duplicate charges even across crashed workers.
- **Ambiguous Timeouts**: If `OutcomeUnknownTimeout` occurs, the job transitions to `AWAITING_RECONCILIATION` (`billing_cycles.status = 'AMBIGUOUS_PENDING'`). Neither retries nor cross-provider failover can proceed until `VerifyPayment`/`FetchPayment` or a signed webhook resolves the original provider attempt.
