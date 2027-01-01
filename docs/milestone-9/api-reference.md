# Milestone 9 API Reference

Full machine-readable specification: [openapi-milestone9.yaml](file:///A:/GolangProjects/Payments/payments/api/openapi-milestone9.yaml) and runnable examples: [intelligence.http](file:///A:/GolangProjects/Payments/payments/api/intelligence.http). All endpoints sit behind JWT authentication (`verifier.Require`) at the API Gateway ([internal/gateway/gateway.go](file:///A:/GolangProjects/Payments/payments/internal/gateway/gateway.go)). Existing `GET /v1/analytics/payments` remains owned by checkout.

## 1. Analytics & Preferences Endpoints
- `GET /v1/analytics/overview` — Multi-currency overview & optional `?reporting_currency=...` conversion
- `GET /v1/analytics/cash-flow` — Itemized inflows, outflows, `net_cash_flow_minor`, and buckets
- `GET /v1/analytics/transactions` — Paginated facts + status summary (`?limit=&offset=&status=&category_id=`)
- `GET /v1/analytics/spending` — Completed outflows (excluding pending & self-transfers) + categories
- `GET /v1/analytics/income` — Completed inflows (excluding refunds from earned income)
- `GET /v1/analytics/categories` — Spending/inflow share breakdown per category
- `GET /v1/analytics/trends` — Timezone-aligned paginated time-series (`daily|weekly|monthly|quarterly|yearly`)
- `GET /v1/analytics/comparison` — Current vs previous window + trailing 3-period average (`insufficient_data` safe)
- `GET /v1/analytics/fees` — Fee volume and effective basis-point fee rate per currency
- `GET /v1/analytics/refunds` — Completed refund volume, counts, and refund rate bps
- `GET /v1/analytics/export` — Formula-safe CSV (`text/csv`) or JSON export (`?format=csv|json`)
- `GET /v1/analytics/preferences` & `PUT /v1/analytics/preferences` — IANA timezone, FY start month, refund/AI preferences

## 2. Categories, Rules & Transaction Categorization
- `GET /v1/categories`, `POST /v1/categories`, `GET /v1/categories/{id}`, `PATCH /v1/categories/{id}`, `DELETE /v1/categories/{id}` (soft archive)
- `GET /v1/transactions/{id}/category`, `PUT /v1/transactions/{id}/category` (sticky user override)
- `GET /v1/categorization/rules`, `POST /v1/categorization/rules`, `PATCH /v1/categorization/rules/{id}`, `DELETE /v1/categorization/rules/{id}`

## 3. Budgets & Savings Goals
- `POST /v1/budgets` (`Idempotency-Key`), `GET /v1/budgets`, `GET /v1/budgets/{id}`, `PATCH /v1/budgets/{id}`
- `POST /v1/budgets/{id}/pause`, `/resume`, `/archive`, `GET /v1/budgets/{id}/progress`, `GET /v1/budgets/{id}/history`
- `POST /v1/savings-goals` (`Idempotency-Key`), `GET /v1/savings-goals`, `GET /v1/savings-goals/{id}`, `PATCH /v1/savings-goals/{id}`
- `POST /v1/savings-goals/{id}/contributions` (`Idempotency-Key` required), `GET /v1/savings-goals/{id}/contributions`
- `POST /v1/savings-goals/{id}/pause`, `/resume`, `/complete`, `/cancel`

## 4. Admin Backfill & Reconciliation (`admin` / `reviewer` Role Required)
- `POST /v1/admin/analytics/backfill`, `GET /v1/admin/analytics/backfill`, `GET /v1/admin/analytics/backfill/{id}`, `POST /v1/admin/analytics/backfill/{id}/resume`
- `POST /v1/admin/analytics/reconcile`, `GET /v1/admin/analytics/reconciliation`, `GET /v1/admin/analytics/reconciliation/exceptions`, `POST /v1/admin/analytics/reconciliation/exceptions/{id}/resolve`
