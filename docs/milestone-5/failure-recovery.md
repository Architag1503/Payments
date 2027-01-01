# Crash Recovery & Ambiguous Outcome Resolution

Recurring billing jobs execute across worker restarts, crashes, timeouts, and duplicate webhook deliveries without duplicating invoices or financial debits.

## 1. Worker Crash Recovery Flow

```mermaid
flowchart TD
    Crash{"Worker crashes at step:"} --> C1["Before Invoice Creation"]
    Crash --> C2["After Invoice Creation, Before Payment"]
    Crash --> C3["After Payment Submitted, Before Result Recorded"]
    Crash --> C4["After Payment SUCCEEDED, Before Job Completed"]

    C1 --> LeaseExp["Lease expires (lease_expires_at <= now)\nRecoverExpiredLeases -> QUEUED"]
    C2 --> LeaseExp
    C3 --> LeaseExp
    C4 --> LeaseExp

    LeaseExp --> Reclaim["Worker 2 claims job\nfencing_token incremented (e.g. 5 -> 6)"]
    Reclaim --> Tx1["Tx1 Check fencing_token & Lock cycle + sub"]
    Tx1 -->|C1| NewInv["CreateOrReuseInvoiceTx -> issues INV-0001\nCalls ExecuteRecurringCharge once"]
    Tx1 -->|C2| ReuseInv["CreateOrReuseInvoiceTx -> reuses existing INV-0001\nCalls ExecuteRecurringCharge once"]
    Tx1 -->|C3| ReconChk["Existing payment found in PENDING/PROCESSING\nQueries provider via FetchPayment before new attempt"]
    Tx1 -->|C4| ShortCircuit["GetPaymentByBillingCycleOpenOrSucceeded finds SUCCEEDED\nSettles invoice & advances period without re-charging PSP"]

    OldWorker["Stale Crashed Worker Wakes Up (fence=5)"] --> Reject["UpdateBillingJobWithFence fails\nWHERE fencing_token = 5 (0 rows)\nMetrics incremented & aborted safely"]
```

## 2. Ambiguous Payment Outcome Resolution (Scenario F)

```mermaid
sequenceDiagram
    participant W as Billing Worker
    participant CHK as checkout.ExecuteRecurringCharge
    participant PSP as Sandbox Provider A
    participant WH as cmd/webhook
    participant DB as PostgreSQL (wallet)

    W->>CHK: ExecuteRecurringCharge(cycle=C1, idempotencyKey=cyc-sub:...)
    CHK->>PSP: CreatePayment(Reference / Idempotency Key)
    Note over CHK,PSP: Network timeout occurs AFTER PSP accepted payment
    PSP-->>CHK: DeadlineExceeded / Timeout (OutcomeUnknownTimeout)

    CHK->>DB: Persist Payment(status=PROCESSING), BillingCycle(status=AMBIGUOUS_PENDING)
    CHK-->>W: Outcome = UNKNOWN (DO NOT FAILOVER TO PROVIDER B)
    W->>DB: BillingJob -> AWAITING_RECONCILIATION, next_retry_at = now + 30s

    alt Option A: Active Verification via ReconcileAmbiguousJobs
        W->>CHK: VerifyPayment(paymentID)
        CHK->>PSP: FetchPayment(providerRef)
        PSP-->>CHK: Status = SUCCEEDED
    else Option B: Asynchronous Signed Webhook Arrives
        PSP->>WH: Signed Webhook Event (charge.succeeded)
        WH->>CHK: HandleProviderEvent(verifiedEvent)
    end

    CHK->>DB: ACID Ledger Settlement (SettleProviderCheckout) & Payment=SUCCEEDED
    CHK->>W: OnSubscriptionPaymentResult(...)
    W->>DB: Mark Invoice PAID, BillingCycle SUCCEEDED, Job COMPLETED, Sub ACTIVE
```

## 3. Guarantees Proven in Automated Tests

- `TestMilestone5ScenariosCD_ConcurrentSchedulerAndCrashRecovery`: Verifies crashed worker post-invoice lease expiration reuses exact invoice number and produces `49900` single debit, plus simultaneous crash recovery + 8 competing schedulers.
- `TestMilestone5WalletAutoDebitStaleFenceAndRetryExhaustion`: Verifies stale fencing token rejection (`ErrConflict`), post-debit crash recovery (`0` duplicate wallet debit), and bounded retry exhaustion (`PAST_DUE` -> `UNPAID`).
- `TestMilestone5ScenariosEF_FailureDunningFailoverAndAmbiguousWebhook`: Verifies confirmed retryable outage fails over cleanly (`sandbox_a` -> `sandbox_b`), whereas `ambiguous_timeout` holds in `AMBIGUOUS_PENDING` / `AWAITING_RECONCILIATION` and settles via duplicate/signed webhook delivery with exact `1` charge.
