# Multi-Currency Financial Intelligence

## 1. Currency Isolation Guarantee
Across `analytics_transaction_facts`, `analytics_daily_metrics`, `analytics_monthly_metrics`, `analytics_category_spending`, `budget_profiles`, and `savings_goals`, Paynest **never adds distinct ISO 4217 currencies directly**.
- Every aggregate endpoint (`/v1/analytics/overview`, `/cash-flow`, `/spending`, `/income`, `/categories`, `/trends`, `/comparison`, `/fees`, `/refunds`) groups strictly by `(currency, actor_role)`.
- All amounts remain exact `int64` minor units (respecting `JPY` 0 decimals, `USD`/`EUR`/`GBP`/`INR` 2 decimals, `KWD` 3 decimals per `internal/fx/convert.go`).

## 2. Converted Reporting Currency & Point-in-Time Valuation Policy
When `?reporting_currency=USD` (or tenant default) is requested on `/v1/analytics/overview`:
1. Paynest first queries `analytics_fx_rates` (`LookupAnalyticsFXRateAt`) for the closest stored historical snapshot `<= window.EndUTC` (preventing today's FX movement from silently rewriting historical reports).
2. If no historical snapshot is stored yet and an `fx.Provider` is configured (`fx.DevRates` in development/sandbox, market feed in production), Paynest resolves the point-in-time rate, persists it to `analytics_fx_rates` with source & timestamp, and converts via `fx.Convert` (`math/big` exact arithmetic, rounding down conservatively).
3. If no FX rate exists for any source currency, Paynest marks `converted_summary.complete = false` and lists every unconvertible currency explicitly in `missing_currencies` rather than substituting an arbitrary rate or dropping data silently.
