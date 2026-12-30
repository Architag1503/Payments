# Billing Interval Calculation & Deterministic Anchors

All billing schedule arithmetic in Paynest is implemented in `internal/subscription/calendar.go` using UTC timestamps (`time.Time.UTC()`) and exact Gregorian calendar rules—never fixed 30-day approximations.

## 1. Supported Intervals

`BillingInterval` in `internal/subscription/types.go` supports:

| Interval | Multiplier Semantics | Guardrail |
|---|---|---|
| `daily` | `interval_count` calendar days (`AddDate(0, 0, n)`) | Rejected (`ErrDailyNotJustified`) unless `billing_settings.daily_justified` explains product rationale |
| `weekly` | `interval_count * 7` calendar days | Supported cleanly across DST boundaries in UTC |
| `monthly` | `interval_count` calendar months with anchor clamping | Preserves original `billing_anchor_day` (1..31) |
| `quarterly` | `interval_count * 3` calendar months | Preserves original `billing_anchor_day` |
| `semi_annually` | `interval_count * 6` calendar months | Preserves original `billing_anchor_day` |
| `annually` | `interval_count * 12` calendar months | Handles Feb 29 leap-day anchors across 4-year and century rules |

## 2. Billing Anchor & Month-End Clamping Rules

```go
// internal/subscription/calendar.go
func DaysInMonth(year int, month time.Month) int {
    return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}
```

Monthly, quarterly, semi-annual, and annual renewals never step naively from the *previous* clamped date. Instead:

1. Subscriptions store immutable `billing_anchor` (`timestamptz`) and `billing_anchor_day` (`integer CHECK (1..31)`).
2. `PeriodAt(anchor, anchorDay, interval, count, periodIndex)` computes total elapsed calendar months from `(anchor.Year(), anchor.Month())`.
3. `NextPeriodEnd(anchor, anchorDay, periodStart, interval, count)` calculates target year and month directly from the original anchor + elapsed months + step, then clamps `anchorDay` via `ClampDay(targetYear, targetMonth, anchorDay)`.

### Verified Examples (`TestCalendarBoundariesAndLeapYears`)

| Scenario | Anchor (UTC) | Cycle Sequence | Notes |
|---|---|---|---|
| Month-end 31st | `2026-01-31 14:30:00Z` | `2026-02-28`, `2026-03-31`, `2026-04-30` | Clamps to Feb 28 then restores automatically to Mar 31 |
| Leap-year Feb 29 | `2024-02-29 09:00:00Z` (annual) | `2025-02-28`, `2026-02-28`, `2027-02-28`, `2028-02-29` | Clamps during non-leap years and restores Feb 29 in 2028 |
| Quarterly | `2026-01-15 00:00:00Z` | `2026-04-15` | Exact 3 calendar months (90 days), not `3 * 30` |
| Semi-annually | `2026-01-15 00:00:00Z` | `2026-07-15` | Exact 6 calendar months (181 days), not `6 * 30` |

## 3. Currency & Minor-Unit Precision

- Amounts are persisted exclusively as `bigint` (`amount_minor`, `subtotal_minor`, `discount_minor`, `tax_minor`, `total_minor`).
- `fx.Currency` and `fx.ValidatePaymentAmount` enforce currency-specific decimal exponents (`INR` = 2 decimals, `JPY` = 0 decimals, `KWD` = 3 decimals) without floating-point arithmetic or implicit FX conversion.
