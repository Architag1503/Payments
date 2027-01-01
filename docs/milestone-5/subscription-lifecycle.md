# Subscription Lifecycle Management

Paynest models subscription state via a strict state machine enforced inside transactional row locks (`LockSubscriptionByID`) in `internal/subscription/service.go`, `internal/subscription/scheduler.go`, and `internal/subscription/collector.go`.

## 1. Validated Lifecycle States

Defined in `internal/subscription/types.go` (`SubscriptionStatus`):

| Status | Meaning | Terminal? | Transition Metric & Audit |
|---|---|---|---|
| `INCOMPLETE` | Created awaiting initial invoice settlement or deferred activation | No | Emits `subscription.created` |
| `TRIALING` | Active trial window (`trial_days > 0`); zero charge until `trial_end` | No | Emits `subscription.trial_started` |
| `ACTIVE` | In good standing for the current `[current_period_start, current_period_end)` | No | Emits `subscription.activated` / `subscription.renewed` |
| `PAST_DUE` | Latest cycle payment failed; dunning retries active or invoice unpaid | No | Emits `subscription.past_due` |
| `PAUSED` | Explicitly paused by merchant/customer; scheduler skips billing cycles | No | Emits `subscription.paused` |
| `CANCELLED` | Stopped immediately or upon completion of paid period | Yes | Emits `subscription.cancelled` |
| `EXPIRED` | Terminated upon trial/setup expiration or retry exhaustion policy | Yes | Emits `subscription.expired` |
| `UNPAID` | Retained post-dunning when retry `final_action = "mark_unpaid"` | No (reactivatable) | Emits `subscription.expired` / `subscription_events` |

Transition eligibility is checked programmatically by `(SubscriptionStatus).CanBecome(next)` using the `allowedTransitions` matrix (`internal/subscription/types.go`).

## 2. Subscription Lifecycle State Machine

```mermaid
stateDiagram-v2
    [*] --> INCOMPLETE : Create subscription (skip_initial_collection = true)
    [*] --> TRIALING : Create subscription (trial_days > 0)
    [*] --> ACTIVE : Create subscription & initial collection SUCCEEDED
    [*] --> PAST_DUE : Initial collection failed / dunning scheduled

    INCOMPLETE --> ACTIVE : Initial invoice settled
    INCOMPLETE --> CANCELLED : Explicit cancellation
    INCOMPLETE --> EXPIRED : Setup window expired

    TRIALING --> ACTIVE : Trial ends & conversion payment SUCCEEDED
    TRIALING --> PAST_DUE : Trial conversion failed (retry scheduled)
    TRIALING --> PAUSED : Pause subscription
    TRIALING --> CANCELLED : Immediate cancel or period-end cancel honored

    ACTIVE --> ACTIVE : Renewal SUCCEEDED (period advances)
    ACTIVE --> PAST_DUE : Renewal failed (retry scheduled)
    ACTIVE --> PAUSED : Pause subscription
    ACTIVE --> CANCELLED : Immediate cancel or period-end cancel honored

    PAST_DUE --> ACTIVE : Retry / webhook / verify settled invoice
    PAST_DUE --> UNPAID : Retries exhausted (final_action = mark_unpaid)
    PAST_DUE --> CANCELLED : Retries exhausted (final_action = cancel) or explicit cancel
    PAST_DUE --> EXPIRED : Retries exhausted (final_action = expire)
    PAST_DUE --> PAUSED : Pause during dunning

    PAUSED --> ACTIVE : Resume subscription (realigned period & authorization verified)
    PAUSED --> CANCELLED : Cancel while paused
    PAUSED --> EXPIRED : Expired while paused

    UNPAID --> ACTIVE : Manual admin/customer recovery payment settled
    UNPAID --> CANCELLED : Cancel unpaid subscription
```

## 3. Cancellation and Pause Behavior

```mermaid
flowchart TD
    Req["POST /v1/subscriptions/{id}/cancel"] --> Authz{"Owner or ops role?"}
    Authz -->|No| NotFound["Return ErrSubscriptionNotFound (404)"]
    Authz -->|Yes| Lock["SELECT ... FOR UPDATE subscriptions row"]
    Lock --> FinalCheck{"Already CANCELLED or EXPIRED?"}
    FinalCheck -->|Yes| Conflict["Return ErrInvalidTransition (409)"]
    FinalCheck -->|No| Mode{"immediate == true?"}

    Mode -->|Yes| SetCancel["Status = CANCELLED\ncancelled_at = now\ncancel_at_period_end = false\nnext_billing_at = NULL"]
    SetCancel --> VoidOpen["Void any open non-settled pending invoices/jobs"]
    VoidOpen --> AuditImm["Insert subscription_events + outbox subscription.cancelled"]

    Mode -->|No (cancel at period end)| KeepActive["Preserve current Status (ACTIVE / TRIALING / PAST_DUE)\ncancel_at_period_end = true\nKeep current_period_end entitlement"]
    KeepActive --> AuditDef["Insert subscription_events (cancellation_scheduled)"]
    AuditDef --> Boundary["At now >= current_period_end:\nDiscoverDueSubscriptions detects cancel_at_period_end = true"]
    Boundary --> Finalize["Transition to CANCELLED without generating a new cycle\nClear next_billing_at\nEmit subscription.cancelled"]
```

- **Pause (`PauseSubscription`)**: Allowed from `ACTIVE`, `TRIALING`, or `PAST_DUE`; clears `next_billing_at` so due discovery ignores paused records, while preserving existing paid invoices.
- **Resume (`ResumeSubscription`)**: Verifies the default `payment_authorizations` mandate is still active (`recurring_authorized=true`, not revoked/expired), realigns `[current_period_start, current_period_end)` starting at `now` using the preserved `billing_anchor_day`, transitions back to `ACTIVE`, and emits `wallet.subscription.resumed.v1`.
- **Single Active Constraint**: Partial unique index `subscriptions_active_customer_plan_idx` prevents duplicate active/trialing/past-due subscriptions for the same `(merchant_id, customer_id, plan_id)`.
