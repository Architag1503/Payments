# Billing-Cycle Identity & Effectively-Once Execution

Paynest guarantees **effectively-once financial settlement per canonical billing cycle** through deterministic cycle keys, relational uniqueness constraints, fenced worker leases, and idempotent payment execution (`internal/subscription/helpers.go`, `collector.go`, `internal/checkout/recurring.go`).

## 1. Canonical Cycle Identity

Every scheduled billing period derives an immutable deterministic key (`CycleIdentity` in `internal/subscription/helpers.go`):

```
cycle_key       = sub:<subscription_id>:<period_start_rfc3339>:<period_end_rfc3339>:<billing_type>
idempotency_key = cyc-sub:<subscription_id>:<period_start_rfc3339>:<period_end_rfc3339>:<billing_type>
```

Enforced in PostgreSQL (`db/wallet/migrations/000015_subscriptions_recurring_billing.up.sql`):
- `UNIQUE (cycle_key)` on `billing_cycles`
- `UNIQUE (subscription_id, period_start, period_end, billing_type)` on `billing_cycles`
- `UNIQUE (billing_cycle_id)` on `billing_jobs`
- `UNIQUE (billing_cycle_id)` on `invoices`
- Partial unique index `payments_cycle_active_or_succeeded_idx` on `payments (billing_cycle_id)` where `status IN ('CREATED', 'PENDING', 'PROCESSING', 'SUCCEEDED')`

Because of these constraints, at most **one** canonical cycle, **one** durable job, **one** canonical invoice, and **one** active or succeeded payment can ever exist for any billing period.

## 2. Idempotent Billing-Cycle & Payment Creation Sequence

```mermaid
sequenceDiagram
    participant S1 as Scheduler Instance 1
    participant S2 as Scheduler Instance 2
    participant DB as PostgreSQL (wallet)
    participant CHK as checkout.ExecuteRecurringCharge

    par Concurrent Tick Discovery
        S1->>DB: LockSubscription & Insert Cycle (ON CONFLICT DO NOTHING)
        S2->>DB: LockSubscription & Insert Cycle (ON CONFLICT DO NOTHING)
    end
    DB-->>S1: Cycle ID = C1 returned
    DB-->>S2: 0 rows (conflict skipped, metric incremented)

    S1->>DB: CreateBillingJobIdempotent(C1) & Claim (fence=1)
    S1->>DB: Tx1 CreateOrReuseInvoiceTx -> INV-0001 (unique on cycle C1)

    Note over S1,CHK: Even if worker passes Tx1 twice after crash recovery
    S1->>CHK: ExecuteRecurringCharge(cycle=C1, fence=1)
    CHK->>DB: Query GetPaymentByBillingCycleOpenOrSucceeded(C1)
    alt Existing SUCCEEDED / PROCESSING Payment Found
        DB-->>CHK: Return existing Payment row (ReusedExisting = true)
        CHK-->>S1: Short-circuit; zero external PSP calls, zero second ledger debit
    else No Active or Settled Payment Exists
        CHK->>DB: Insert Payment under payments_cycle_active_or_succeeded_idx
        CHK->>CHK: Invoke Smart Routing + PSP Adapter with per-attempt key
        CHK->>DB: Settle double-entry ledger & mark Invoice PAID atomically
    end
```

## 3. Critical Crash & Race Protections

| Failure Mode | Protection Mechanism | Observed Outcome |
|---|---|---|
| Concurrent identical `POST /v1/subscriptions` calls | Pre-tx lookup + `subscriptions_merchant_idem_idx` catch & replay (`lookupCreateSubscriptionReplay`) | One subscription row committed; peer calls replay `(replayed=true)` or return `ErrKeyReused` |
| Duplicate scheduler ticks | `LockSubscriptionByID` + `ON CONFLICT (cycle_key) DO NOTHING` | Exactly one `billing_cycles` row |
| Crash after invoice creation, before payment | `CreateOrReuseInvoiceTx` reads `cycle.InvoiceID` / `GetInvoiceByBillingCycle` | Exact invoice number (`INV-...`) reused; zero orphaned duplicates |
| Crash after payment succeeds, before job/cycle completion | `GetPaymentByBillingCycleOpenOrSucceeded` sees `SUCCEEDED` payment and settles cycle/invoice/period cleanly | Zero second PSP charge; zero duplicate ledger posting |
| Concurrent claim after lease expiration | Monotonic `fencing_token`; `ExpectedFencingToken` check inside `checkout` and `UpdateBillingJobWithFence` | Stale worker rejected (`ErrConflict`) without executing charge |
