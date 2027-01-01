# Budget Management & Threshold Alerts

Implemented in [budgets.go](file:///A:/GolangProjects/Payments/payments/internal/intelligence/budgets.go).

## 1. Budget Profiles & Immutable Historical Periods
- **`budget_profiles`** stores `tenant_id`, `owner_user_id`, `name`, optional `category_id`, optional `target_merchant_id`, `currency`, `limit_amount_minor` (`int64 > 0`), `period_type` (`weekly`, `monthly`, `custom`), valid IANA `timezone`, `alert_thresholds_pct` (default `[50, 75, 90, 100]`), `include_refunds_offset`, `status` (`ACTIVE`, `PAUSED`, `ARCHIVED`), and `version`.
- **`budget_periods`** materializes historical closed windows with `profile_version` and the snapshot limit active for that period so editing a budget mid-year NEVER rewrites historical reports.

## 2. Budget Accounting Rules
- Only completed outgoing expenses (`status = 'completed' AND direction = 'outflow' AND is_self_transfer = false AND exclude_from_budget = false`) count toward `spent_minor`.
- Pending/initiated/failed payments are **never** counted as spent.
- Self-wallet transfers (`is_self_transfer = true`) are **excluded** from budgets.
- Completed refunds (`metric_bucket = 'refund'`) are deducted when `include_refunds_offset = true`:
  `net_spent_minor = spent_minor - refunded_minor`, `remaining_minor = max(0, limit - net_spent_minor)`, `over_budget_minor = max(0, net_spent_minor - limit)`.
- `projected_spending_minor` estimates full-period spend (`net_spent * total_period_seconds / elapsed_seconds`) once `>= 1h` has elapsed in the active window.

## 3. Deduplicated Notification Alerts
- `evaluateSingleBudgetTx` runs inside the fact-projection transaction and inserts rows into `budget_alert_history` using `ON CONFLICT (budget_period_id, threshold_pct) DO NOTHING RETURNING *`.
- Only newly inserted threshold rows enqueue `walletevents.BudgetThresholdReached` into the `wallet` `outbox` table, guaranteeing **zero duplicate notifications** even across retries, refund reductions, or concurrent transaction bursts, and isolating payment settlement from email delivery failures.
