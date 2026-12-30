# Payment Retries & Dunning Engine

Paynest implements configurable payment failure classification, bounded retry schedules, dunning escalation, and customer recovery notifications in `internal/subscription/retry.go` and `internal/subscription/collector.go`.

## 1. Failure Classification Matrix

`EvaluateRetryDecision` classifies failures cleanly without conflating transient provider outages, insufficient funds, revoked mandates, and ambiguous outcomes:

| Classification / Code | Outcome | Retryable? | Dunning Action |
|---|---|---|---|
| `unknown_payment_outcome` / `ambiguous_outcome` | `OutcomeUnknownTimeout` | **No (blocked)** | Hold job in `AWAITING_RECONCILIATION`, schedule status poll (+30s) or await webhook |
| `revoked_mandate`, `expired_payment_method`, `missing_authorization`, `authorization_revoked`, `authorization_expired`, `invalid_mandate`, `FailureInvalidRequest` | Definite non-retryable | **No** | Do NOT waste retries; mark cycle `FAILED` & escalate via `final_action` / `PAST_DUE` |
| `insufficient_funds`, `customer_declined` | Customer decline | Yes (per policy) | Move sub to `PAST_DUE`, schedule Retry `k` (`WAITING_RETRY`), emit `payment.retry_scheduled` & `invoice.payment_failed` |
| `provider_timeout`, `provider_unavailable`, `provider_rate_limit`, `provider_internal_error` | Infrastructure failure | Yes (per policy) | Safe failover may execute synchronously on attempt if eligible peer PSP exists; otherwise `PAST_DUE` + scheduled retry |

## 2. Retry & Dunning Workflow

```mermaid
flowchart TD
    Result["ExecuteRecurringCharge Outcome"] --> OutcomeCheck{"Outcome?"}

    OutcomeCheck -->|SUCCEEDED| Recover{"Was subscription PAST_DUE?"}
    Recover -->|Yes| EmitRec["Mark Invoice PAID, Sub ACTIVE\nEmit payment.recovered & subscription.renewed"]
    Recover -->|No| EmitPaid["Mark Invoice PAID, Advance Period\nEmit invoice.paid"]

    OutcomeCheck -->|UNKNOWN / ambiguous_outcome| Hold["HOLD IN AWAITING_RECONCILIATION\nNever issue blind second charge\nSchedule VerifyPayment in +30s"]

    OutcomeCheck -->|FAILED| Classify["EvaluateRetryDecision(now, policy, attemptNum)"]
    Classify --> PermCheck{"Revoked mandate or\ninvalid_request?"}
    PermCheck -->|Yes| PermFail["Mark BillingCycle FAILED, Job FAILED_FINAL\nTransition Sub PAST_DUE / UNPAID\nNotify customer to update payment method"]

    PermCheck -->|No| Budget{"retriesUsed < policy.MaxRetries?"}
    Budget -->|Yes| QueueRetry["Transition Sub -> PAST_DUE\nBillingJob -> WAITING_RETRY (available_at = now + offset)\nEmit payment.retry_scheduled & invoice.payment_failed"]
    QueueRetry --> NextTick["At available_at: Scheduler claims same Cycle & Invoice\nNew BillingAttempt (attempt_number + 1)"]

    Budget -->|No (Retries Exhausted)| FinalPolicy{"policy.FinalAction?"}
    FinalPolicy -->|mark_unpaid| SetUnpaid["Sub -> UNPAID, Cycle FAILED"]
    FinalPolicy -->|cancel| SetCancel["Sub -> CANCELLED, Cycle FAILED"]
    FinalPolicy -->|expire| SetExpire["Sub -> EXPIRED, Cycle FAILED"]
```

## 3. Configurable Development Retry Schedule

Migration `000015` seeds `default-dunning-schedule` (`platform_default`, `version=1`):
- Retry 1: `86400` seconds (1 day after initial failure)
- Retry 2: `259200` seconds (3 days)
- Retry 3: `432000` seconds (5 days)
- `max_retries = 3` (maximum 4 total collection attempts including initial charge), `final_action = "mark_unpaid"`.

Note: These seeded intervals are development/test defaults (`DefaultRetryPolicy()`), not prescriptive commercial recommendations. Platform operators (`POST /v1/retry-policies` with `scope="platform_default"`, admin only) and merchants (merchant-scoped policy) can configure custom retry schedules up to `max_retries <= 10`.

## 4. Customer Notifications (`cmd/notification`)

Every billing milestone publishes transactional outbox events (`walletevents.*`) consumed asynchronously via NATS by `cmd/notification`, rendering idempotent email templates in `internal/notification/message.go`:
- Subscription lifecycle: `created`, `trial_started`, `activated`, `paused`, `resumed`, `cancelled`, `expired`, `renewed`.
- Billing & dunning: `invoice.created`, `invoice.paid`, `invoice.payment_failed`, `payment.retry_scheduled`, `payment.recovered`.
