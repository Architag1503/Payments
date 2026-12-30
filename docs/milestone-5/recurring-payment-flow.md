# Recurring Payment Collection & Smart Routing Integration

Subscriptions never bypass Milestone 3 checkout orchestration or Milestone 4 smart routing. All recurring debits flow from `internal/subscription/collector.go` into `internal/checkout/recurring.go` (`ExecuteRecurringCharge`).

## 1. End-to-End Payment Collection Sequence

```mermaid
sequenceDiagram
    participant W as Billing Worker (collector.go)
    participant CHK as checkout.ExecuteRecurringCharge
    participant RTR as routing.Service
    participant PSP as Provider Adapter (Sandbox A / B)
    participant LED as wallet.Service (Double-Entry Ledger)
    participant WH as cmd/webhook
    participant SUB as subscription.OnSubscriptionPaymentResult

    W->>CHK: ExecuteRecurringCharge(cycleID, invoiceID, authz, RequiresRecurring)
    CHK->>CHK: Verify fencing token & existing cycle payment
    alt Method == paynest_wallet
        CHK->>LED: SettleWalletCheckout (payer wallet -> merchant wallet)
    else External PSP Mandate (card / upi)
        CHK->>RTR: RoutePayment(RequiresRecurring=true, AllowedProviders)
        RTR->>RTR: Filter capability supports_recurring=true & closed circuits
        RTR-->>CHK: Decision + OrderedProviders + SelectionReason
        CHK->>PSP: CreatePayment(MandateID, IsRecurring=true, IdempotencyKey=pay_<id>_att_<n>)
        alt Definite Retryable Failure & Safe Failover Allowed
            CHK->>RTR: Select failover provider excluding prior attempt
            CHK->>PSP: CreatePayment on secondary recurring provider
        else SUCCEEDED
            CHK->>LED: SettleProviderCheckout (clearing -> merchant wallet)
        else TIMEOUT / UNKNOWN Outcome
            CHK-->>W: Outcome=UNKNOWN, Status=PROCESSING (Ambiguous Hold)
            WH-->>CHK: Async signed webhook (HandleProviderEvent)
        end
    end
    CHK->>SUB: OnSubscriptionPaymentResult(...)
    SUB->>SUB: Settle Invoice PAID, advance period, OR schedule retry/reconcile
```

## 2. Routing Safety for Recurring Traffic

- In `internal/routing/engine.go`, setting `RoutingRequest.RequiresRecurring = true` enforces a hard eligibility filter rejecting any provider where `SupportsRecurring == false` (`ErrRecurringNotSupported` / reason code `recurring_not_supported`).
- Verified in `TestMilestone5ScenariosAB` and live Compose: `sandbox_c` (`SupportsRecurring: false`) is excluded prior to scoring, while `sandbox_a`, `sandbox_b`, and `sandbox` (`SupportsRecurring: true`) compete under the active routing policy.
- If a mandate token belongs specifically to one PSP (`payment_authorizations.provider_code != ""`), `collector.go` constrains `AllowedProviders` to that provider so tokens are never sent to an incompatible gateway.

## 3. Financial Double-Entry Settlement

- **External PSP Payments**: `SettleProviderCheckout` debits `provider_clearing` liability and credits the merchant's currency-matched wallet (`merchWallet`), persisting the exact double-entry `transactions` + `entries` ID into `payments.internal_transaction_id`.
- **Paynest Wallet Auto-Debit**: `SettleWalletCheckout` atomically debits the customer's authorized wallet (`payer_wallet_id`) and credits the merchant's wallet with double-entry ledger balance guaranteed by `checkBooks` triggers/constraints.

## 4. Webhook & Hook Synchronization

When a recurring payment initially returns `PENDING` or `UNKNOWN` (timeout) and is later confirmed asynchronously via `cmd/webhook` -> NATS `wallet.internal.provider_events.v1` -> `checkout.HandleProviderEvent` (or `VerifyPayment`), `internal/checkout/service.go` invokes the registered `SubscriptionPaymentHook` (`Service.OnSubscriptionPaymentResult`), settling the invoice `PAID`, clearing `AWAITING_RECONCILIATION`, and advancing the subscription back to `ACTIVE`.
