# Milestone 3: Formal State Machines

Paynest enforces strict database `CHECK` constraints alongside domain state-transition tables (`internal/checkout/state.go`) so terminal states can never be overwritten by delayed callbacks, duplicate webhooks, or concurrent retries.

---

## 1. Payment State Machine

### States
- `CREATED` — Payment record created internally for a checkout attempt; provider/wallet execution has not yet begun.
- `PENDING` — Payment requires asynchronous action or delayed confirmation (e.g., customer redirect, pending Sandbox scenario, awaiting external webhook).
- `PROCESSING` — Payment execution is actively in flight (locked for wallet debit/ledger commit or provider confirmation).
- `SUCCEEDED` *(Terminal)* — Financial settlement succeeded and balanced double-entry ledger transaction is committed (`internal_transaction_id` is `NOT NULL`).
- `FAILED` *(Terminal)* — Execution failed due to declined payment, insufficient funds, frozen wallet, or permanent provider rejection.
- `EXPIRED` *(Terminal)* — Payment exceeded checkout session / link expiry window before settlement (`0` ledger impact).
- `CANCELLED` *(Terminal)* — Cancelled by merchant/customer prior to completion (`0` ledger impact).

### Diagram

```mermaid
stateDiagram-v2
    [*] --> CREATED
    CREATED --> PROCESSING : Begin execution
    CREATED --> PENDING : Async provider session initialized
    CREATED --> FAILED : Pre-execution validation / risk failure
    CREATED --> EXPIRED : Session expired before attempt
    CREATED --> CANCELLED : Caller cancelled before execution

    PENDING --> PROCESSING : Webhook / verify callback starts settlement
    PENDING --> SUCCEEDED : Verified settlement committed to ledger
    PENDING --> FAILED : Provider declined / callback failure
    PENDING --> EXPIRED : Timeout / session expiration worker
    PENDING --> CANCELLED : Cancelled while awaiting customer action

    PROCESSING --> SUCCEEDED : Atomic ledger TX committed
    PROCESSING --> PENDING : Transient indeterminate state (await webhook)
    PROCESSING --> FAILED : Insufficient funds / frozen / provider rejection
    PROCESSING --> EXPIRED : Reconciliation window expired without funds

    SUCCEEDED --> [*]
    FAILED --> [*]
    EXPIRED --> [*]
    CANCELLED --> [*]
```

### Transition Rules & Invariants

| From | Allowed Next States | Guard / Invariant |
|---|---|---|
| `CREATED` | `PROCESSING`, `PENDING`, `FAILED`, `EXPIRED`, `CANCELLED` | Initial payment record only (`internal_transaction_id IS NULL`) |
| `PENDING` | `PROCESSING`, `SUCCEEDED`, `FAILED`, `EXPIRED`, `CANCELLED` | Delayed callback only transitions via `SELECT ... FOR UPDATE` inside ledger TX |
| `PROCESSING` | `SUCCEEDED`, `PENDING`, `FAILED`, `EXPIRED` | Moving to `SUCCEEDED` **requires** committing `transactions` + balanced `entries` in the same TX |
| `SUCCEEDED` | *(none)* | Immutable terminal state; duplicate `succeeded` callbacks are no-ops; late `failed`/`expired`/`cancelled` callbacks are **ignored & audited** as stale conflicts |
| `FAILED` | *(none)* | Terminal state; no funds debited from wallet or clearing account |
| `EXPIRED` | *(none)* | Terminal state; cannot be resurrected by late webhooks without opening a new payment |
| `CANCELLED` | *(none)* | Terminal state; cannot transition back to `PENDING` or `SUCCEEDED` |

Every accepted state transition inserts an immutable row into `payment_state_events` (from which `UPDATE` and `DELETE` are revoked for `wallet_app`).

---

## 2. Payment Link Lifecycle

```mermaid
stateDiagram-v2
    [*] --> active
    active --> active : Reusable link records payment\nor updates permitted metadata
    active --> completed : Single-use (reusable=false) payment SUCCEEDED
    active --> expired : expires_at <= now() (lazy or job sweep)
    active --> deactivated : Merchant POST /deactivate

    completed --> [*]
    expired --> [*]
    deactivated --> [*]
```

- **Expiry & Revocation:** Expired (`expires_at <= now()`) and `deactivated` or `completed` single-use links refuse new `checkout_sessions` with `422 payment_link_inactive` / `payment_link_expired`.
- **Completed Link vs. In-Flight Session:** When a single-use link transitions to `completed`, concurrent open sessions cannot execute a second successful payment (`SELECT ... FOR UPDATE` on `payment_links` inside payment commit checks `status = 'active'`).

---

## 3. Checkout Session Lifecycle

```mermaid
stateDiagram-v2
    [*] --> open
    open --> processing : Customer submits pay request
    open --> expired : expires_at <= now()
    open --> cancelled : Payment link deactivated

    processing --> open : Execution failed permanently (customer may retry within expiry)\nor pending method canceled
    processing --> completed : Payment SUCCEEDED
    processing --> expired : Session expires without settlement

    completed --> [*]
    expired --> [*]
    cancelled --> [*]
```

---

## 4. Provider Webhook Event State Machine (`webhook` DB)

```mermaid
stateDiagram-v2
    [*] --> received : Signature + timestamp verified,\nUNIQUE(provider, provider_event_id)
    received --> processing : Worker claims lease
    processing --> processed : Wallet callback RPC ack OK
    processing --> retry : Transient RPC/network error (exponential backoff)
    processing --> dead_letter : Permanent payload error OR retries exhausted
    retry --> processing : Worker re-claims when next_attempt_at <= now()
    dead_letter --> received : Manual replay POST /v1/webhooks/provider-events/{id}/replay
```
