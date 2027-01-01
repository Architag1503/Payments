# Subscription Plan Changes, Price Versioning & Proration

Paynest preserves historical contract pricing using immutable `subscription_prices` snapshots and handles upgrades/downgrades via explicit policies in `internal/subscription/plans.go`, `service.go` (`ChangePlan`), and `proration.go`.

## 1. Immutable Price Versioning

- Each plan starts at `version = 1` with an associated row in `subscription_prices`.
- Updating plan pricing via `PATCH /v1/subscription-plans/{id}` increments `subscription_plans.version`, inserts a **new** active `subscription_prices` row (`effective_from = now()`), and sets `effective_until = now()` on the prior price version—without rewriting existing `subscriptions` rows (`price_version_id`, `amount_minor`).
- Existing subscribers continue paying their contracted `price_version_id` amount at renewal unless explicitly changed via `ChangePlan`.
- Issued `invoices` embed `plan_snapshot` (`jsonb`) capturing the exact price version at generation time and are never modified retroactively.

## 2. Explicit Plan Change Policies (`ChangePlanInput.ProrationPolicy`)

`POST /v1/subscriptions/{id}/change-plan` requires an explicit policy (never silently prorating):

| Policy | Behavior | Currency Check |
|---|---|---|
| `none` / `next_cycle` | Stores `pending_plan_id`, `pending_price_version_id`, and `pending_change_effective_at = current_period_end`. Next scheduler discovery applies the new price cleanly at period renewal. | Enforces matching `currency` (`ErrCurrencyMismatch` if mismatched) |
| `immediate` | Updates `plan_id`, `price_version_id`, `amount_minor`, `billing_interval`, `interval_count` immediately while preserving `[current_period_start, current_period_end)`. Runs exact integer proration if active/trialing. | Rejects cross-currency change explicitly |

## 3. Exact Minor-Unit Proration Calculator (`CalculateProration`)

Implemented in `internal/subscription/proration.go` using `math/big` exact rational arithmetic and **half-up** integer rounding—never IEEE-754 floating point:

```text
total_seconds     = period_end.Sub(period_start)  [in integer seconds]
remaining_seconds = period_end.Sub(change_at)

unused_credit_minor = round_half_up(old_amount_minor * remaining_seconds / total_seconds)
new_charge_minor    = round_half_up(new_amount_minor * remaining_seconds / total_seconds)
net_amount_minor    = new_charge_minor - unused_credit_minor
```

- **Positive Net (`net_amount_minor > 0`, Upgrade)**: Generates a canonical `proration_adjustment` `billing_cycles` row (`CycleIdentity(..., BillingProrationAdjustment)`), creates an immutable adjustment invoice (`proration_charge` line item), and charges through `ExecuteRecurringCharge` + smart routing.
- **Zero Net (`net_amount_minor == 0`, Equal Price)**: Updates plan assignment without generating a zero-value charge invoice.
- **Negative Net (`net_amount_minor < 0`, Immediate Downgrade Credit)**: Records the exact calculated credit adjustment event (`proration_credit`) without modifying already settled historical invoices.
