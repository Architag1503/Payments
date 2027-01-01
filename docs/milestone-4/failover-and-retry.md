# Safe Failover & Retry Architecture

## 1. Financial Safety Principle

A failed HTTP call does **not** guarantee the provider did not create a charge. Paynest strictly separates definite non-charge failures from ambiguous in-flight timeouts so **no payment is ever double-charged**.

---

## 2. Failover Handling Flowchart

```mermaid
flowchart TD
    Exec["Execute Provider Attempt\n(idempotency = payment_id:provider:round)"] --> Result{"Classify Outcome"}
    Result -- "confirmed_success" --> Settle["Tx: Insert Attempt (succeeded) +\nSettleProviderCheckout + Complete Session"]
    Result -- "accepted_pending" --> Pending["Tx: Insert Attempt (pending) +\nPayment -> PENDING (await webhook / VerifyPayment)"]
    Result -- "confirmed_failure\n(customer_declined / invalid_request)" --> Fail["Tx: Insert Attempt (failed) +\nPayment -> FAILED (No Failover, No Circuit Trip)"]
    Result -- "pre_send_failure OR\ndefinite_rejection (infra fault)" --> TripCB["Record Infra Failure on Circuit"]
    TripCB --> CanFail{"Safe Candidate Left\n& round < max_rounds?"}
    CanFail -- "Yes" --> SelectNext["Re-evaluate Engine\n(exclude attempted providers)\nPersist New routing_decision\n(failover_from_attempt_id)"]
    SelectNext --> Exec
    CanFail -- "No" --> Fail
    Result -- "unknown_timeout\n(ErrAmbiguousOutcome)" --> Hold["BLOCK FAILOVER\nInsert Attempt (status = unknown)\nHold Payment in PROCESSING\n(failure_code = ambiguous_outcome)"]
```

---

## 3. Unknown Payment Outcome Resolution

```mermaid
sequenceDiagram
    autonumber
    participant Client
    participant Checkout as Checkout Service
    participant PSPA as Provider A
    participant PSPB as Provider B
    participant Worker as ReconcileAmbiguousPayments / Webhook

    Client->>Checkout: PaySession (payment_id = P)
    Checkout->>PSPA: CreateCheckoutSession (P:sandbox_a:r1)
    Note over PSPA: Accepts payment internally, response drops/times out in flight
    PSPA-->>Checkout: ErrAmbiguousOutcome (OutcomeUnknownTimeout)
    Checkout->>Checkout: Insert provider_attempts(status='unknown')\nKeep payments(status='PROCESSING', failure_code='ambiguous_outcome')
    Note over Checkout,PSPB: Provider B is NEVER invoked (blind failover strictly blocked)
    Checkout-->>Client: 202 Accepted {id: P, status: PROCESSING, failure_code: ambiguous_outcome}

    alt Path A: Active Verification / Background Reconciliation
        Worker->>PSPA: VerifyPayment(P, provider_ref)
        PSPA-->>Worker: Status = SUCCEEDED
        Worker->>Checkout: SettleProviderCheckout(P) -> SUCCEEDED (once)
    else Path B: Signed Inbound Provider Webhook
        PSPA->>Worker: POST /v1/webhooks/providers/sandbox_a (provider_ref = sandbox_a_<P>)
        Worker->>Checkout: HandleProviderEvent -> Lock PROCESSING payment P -> SettleProviderCheckout(P) -> SUCCEEDED
    end
```

---

## 4. Retry & Failover Eligibility Decision Table

| `AttemptOutcome` | `FailureClass` | Intra-Provider Retry? | Cross-Provider Failover? | Payment State Action |
|---|---|---|---|---|
| `confirmed_success` | *(none)* | No | No | `PROCESSING -> SUCCEEDED` (ledger credit once) |
| `accepted_pending` | *(none)* | No | No | `PROCESSING -> PENDING` (await callback/verify) |
| `confirmed_failure` | `customer_declined` | No | **No** | `PROCESSING -> FAILED` |
| `definite_rejection` | `invalid_request` | No | **No** | `PROCESSING -> FAILED` |
| `pre_send_failure` | `connection_failure`, `provider_timeout` | Bounded exp. backoff + jitter (when single candidate) | **Yes** | Retry or failover under same `payment_id` |
| `definite_rejection` | `provider_unavailable`, `rate_limited`, `provider_internal_error`, `auth_config_error` | Bounded exp. backoff + jitter (respects `Retry-After`) | **Yes** | Failover to next eligible provider |
| `unknown_timeout` | `provider_timeout` (`ErrAmbiguousOutcome`) | **NEVER** | **NEVER** | Stay `PROCESSING` (`ambiguous_outcome`), verify/reconcile |

---

## 5. Idempotency Key Isolation & Backoff Policy

- **Logical Payment Identity:** All provider attempts on a checkout payment share the same `payments.id` UUID, ensuring `payments_session_succeeded_idx` and ledger `description` prevent duplicate settlement.
- **Provider-Scoped Attempt Idempotency Keys:** Derived as `<payment_id>:<provider_code>:r<round>`. Retries against the same provider reuse its scoped key; failing over to Provider B derives a distinct `<payment_id>:<provider_b>:r2` key so incompatible idempotency keys are never shared across PSPs.
- **Exponential Backoff with Jitter:** `provider.ExecuteWithPolicy` waits `BaseBackoff * 2^(attempt-1)` plus up to `25%` random jitter, honors `ProviderError.RetryAfter` headers/hints, enforces `Policy.Timeout` per call, and stops immediately on parent `ctx.Done()`.
