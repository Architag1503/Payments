# Savings Goals & Contribution Architecture

Implemented in [savings.go](file:///A:/GolangProjects/Payments/payments/internal/intelligence/savings.go).

## 1. Strict Financial Segregation: Tracking-Only vs Real Wallet Transfer
Paynest enforces an explicit database check constraint on `savings_goal_contributions`:
```sql
CHECK ((contribution_mode = 'wallet_transfer') = (ledger_transaction_id IS NOT NULL))
```
- **`tracking_only` mode (default)**: Tracks progress in `savings_goals.current_amount_minor` and appends to `savings_goal_contributions` (`ledger_transaction_id = NULL`). Never fabricates ledger transactions or false wallet balances, and explicitly reports `"segregated_funds_in_ledger": false`.
- **`wallet_transfer` mode**: Requires an owned `linked_wallet_id` matching the goal currency and an owned `source_wallet_id` on contribution. Executes a real, balanced double-entry ledger transfer via `wallet.Service.Transfer` inside the atomic contribution transaction and records `ledger_transaction_id` referencing `transactions(id)`, reporting `"segregated_funds_in_ledger": true`.

## 2. Lifecycle State Machine & Pace Metrics
- States: `ACTIVE`, `PAUSED`, `COMPLETED`, `CANCELLED`, `EXPIRED`.
- Valid transitions: `ACTIVE <-> PAUSED`, `ACTIVE|PAUSED -> COMPLETED`, `ACTIVE|PAUSED -> CANCELLED`, and worker-driven `ACTIVE -> EXPIRED` when `target_date < now()` and target is unmet (`ExpireOverdueGoals`).
- Contributions require a unique `Idempotency-Key` header enforced via both `idempotency.Store` and `UNIQUE (goal_id, idempotency_key)` (returning HTTP `200` on exact replay or `409 Conflict` if re-submitted with a different amount).
- Progress response computes `remaining_amount_minor`, `completion_pct`, `required_per_month_minor` (when `target_date` is set), and `estimated_completion_at` (when at least 2 contributions & `>= 1` elapsed day establish an observed savings pace).
