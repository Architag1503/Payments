# Milestone 9 Event Contracts (`WALLET` & `TRANSFER`)

Defined in [walletevents/events.go](file:///A:/GolangProjects/Payments/payments/internal/wallet/walletevents/events.go) and [transferevents/events.go](file:///A:/GolangProjects/Payments/payments/internal/transfer/transferevents/events.go). All events travel inside `events.Event` (`id`, `type`, `aggregate_id`, `occurred_at`, `data`).

## 1. Existing Contracts Reused (Unmodified)
- **`WALLET` Stream**: `wallet.deposit.completed.v1`, `wallet.transfer.completed.v1`, `wallet.conversion.completed.v1`, `wallet.payment.created.v1`, `wallet.payment.succeeded.v1`, `wallet.payment.failed.v1`, `wallet.payment.expired.v1`, `wallet.payment.cancelled.v1`, `wallet.payment.recovered.v1`, `wallet.escrow.held.v1`, `wallet.escrow.released.v1`, `wallet.escrow.partially_released.v1`, `wallet.escrow.refunded.v1`, `wallet.escrow.partially_refunded.v1`, `wallet.payout.queued.v1`, `wallet.payout.succeeded.v1`, `wallet.payout.failed.v1`, `wallet.payout.reversed.v1`, `wallet.dispute.created.v1`, `wallet.dispute.adjustment_completed.v1`.
- **`TRANSFER` Stream**: `transfer.completed.v1`, `transfer.failed.v1`, `transfer.review_required.v1`.

## 2. Additive Versioned `.v1` Contracts Added in Milestone 9
1. **`wallet.payment.refunded.v1`** (`walletevents.PaymentRefundEvent`):
   Emitted atomically via `wallet` outbox inside [checkout/refund.go](file:///A:/GolangProjects/Payments/payments/internal/checkout/refund.go) when a checkout payment refund (wallet or provider) reaches `SUCCEEDED`.
2. **`wallet.budget.threshold_reached.v1`** (`walletevents.BudgetThresholdEvent`):
   Emitted atomically via `wallet` outbox when an active budget period reaches a configured percentage threshold (`50%`, `75%`, `90%`, `100%`, or `101` for over-budget) and inserts a unique row into `budget_alert_history`. Consumed by `notification` ([internal/notification/message.go](file:///A:/GolangProjects/Payments/payments/internal/notification/message.go)) and `webhook`.
3. **`wallet.savings_goal.completed.v1`** (`walletevents.SavingsGoalEvent`):
   Emitted atomically when a savings goal reaches or exceeds `target_amount_minor` or is explicitly completed. Consumed by `notification` and `webhook`.
