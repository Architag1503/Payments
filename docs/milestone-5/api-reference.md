# Subscription & Recurring Billing API Reference

All Milestone 5 HTTP endpoints are served by `cmd/wallet` via `internal/subscription/http.go` and exposed publicly at `cmd/gateway` (`:8080`) behind Ed25519 JWT authentication (`verifier.Require`), Redis rate limiting, and RBAC checks.

Machine-readable specification: [openapi-milestone5.yaml](file:///a:/GolangProjects/Payments/payments/api/openapi-milestone5.yaml)

## 1. Endpoint Catalog

### Authorizations & Retry Policies

| Method | Path | Role Scope | Notes |
|---|---|---|---|
| `POST` | `/v1/payment-authorizations` | Authenticated | Stores non-secret mandate or wallet auto-debit authorization; rejects raw PAN/CVV |
| `GET` | `/v1/payment-authorizations` | Merchant / `view=customer` | Tenant-isolated list |
| `GET` | `/v1/payment-authorizations/{id}` | Owner or `admin`/`reviewer` | Returns non-secret authorization metadata |
| `POST` | `/v1/payment-authorizations/{id}/revoke` | Merchant or Customer owner | Marks revoked immediately; future billing cycles fail authorization check |
| `POST` | `/v1/retry-policies` | Merchant or `admin` (`platform_default`) | Configures retry intervals & `max_retries` |
| `GET` | `/v1/retry-policies/active` | Authenticated | Returns effective policy for caller |

### Subscription Plans

| Method | Path | Role Scope | Notes |
|---|---|---|---|
| `POST` | `/v1/subscription-plans` | Merchant | Creates plan + PriceVersion v1; validates integer `amount_minor` & `tax_mode` |
| `GET` | `/v1/subscription-plans` | Merchant | Cursor-paginated list filtered by `status` / `currency` |
| `GET` | `/v1/subscription-plans/{id}` | Owner or Ops | Returns plan + full immutable `price_versions` list |
| `PATCH` | `/v1/subscription-plans/{id}` | Merchant | Updates metadata and/or mints new immutable price version |
| `POST` | `/v1/subscription-plans/{id}/archive` | Merchant | Archives plan permanently |
| `POST` | `/v1/subscription-plans/{id}/activate` | Merchant | Re-enables deactivated non-archived plan |
| `POST` | `/v1/subscription-plans/{id}/deactivate` | Merchant | Stops new subscriptions without affecting active subscribers |
| `GET` | `/v1/subscription-plans/{id}/subscriptions` | Owner or Ops | Lists subscriptions on plan |

### Subscriptions

| Method | Path | Role Scope | Notes |
|---|---|---|---|
| `POST` | `/v1/subscriptions` | Merchant (`Idempotency-Key` supported) | Validates recurring authorization, initializes trial or initial cycle + invoice + payment collection |
| `GET` | `/v1/subscriptions` | Merchant / `view=customer` | Cursor-paginated list supporting `status`, `plan_id`, `customer_id` |
| `GET` | `/v1/subscriptions/{id}` | Owner or Ops | Full subscription state |
| `POST` | `/v1/subscriptions/{id}/cancel` | Owner or Ops | `immediate=true` or `at_period_end` |
| `POST` | `/v1/subscriptions/{id}/pause` | Owner or Ops | Clears `next_billing_at`; preserves past invoices |
| `POST` | `/v1/subscriptions/{id}/resume` | Owner or Ops | Verifies authorization & realigns active billing period |
| `POST` | `/v1/subscriptions/{id}/change-plan` | Owner or Ops | `next_cycle` / `none` / `immediate` minor-unit proration |
| `GET` | `/v1/subscriptions/{id}/invoices` | Owner or Ops | Subscription invoice history |
| `GET` | `/v1/subscriptions/{id}/events` | Owner or Ops | Immutable `subscription_events` log |

### Invoices & Billing Visibility

| Method | Path | Role Scope | Notes |
|---|---|---|---|
| `GET` | `/v1/invoices` | Merchant / `view=customer` | Date range (`from`/`to` RFC3339), status filter, cursor pagination |
| `GET` | `/v1/invoices/{id}` | Owner or Ops | Immutable invoice + embedded line items |
| `GET` | `/v1/invoices/{id}/line-items` | Owner or Ops | Line items detail |
| `POST` | `/v1/invoices/{id}/void` | Merchant or `admin` | Voids `DRAFT`/`OPEN`; rejects `PAID` (`409` `ErrInvoiceImmutable`) |
| `GET` | `/v1/billing/cycles` | Merchant or Ops | Canonical cycles list |
| `GET` | `/v1/billing/cycles/{id}` | Owner or Ops | Canonical cycle detail |
| `GET` | `/v1/billing/attempts` | Merchant or Ops | Attempt trace with error classification |
| `GET` | `/v1/billing/summary` | Merchant (`merchant_id` query for Ops) | Active counts, cycle stats, per-currency integer MRR equivalents (`recurring_by_currency`) |

### Operational Administration

| Method | Path | Role Scope | Notes |
|---|---|---|---|
| `GET` | `/v1/admin/billing/jobs` | `admin` or `reviewer` | Inspect queued, claimed, `WAITING_RETRY`, and `AWAITING_RECONCILIATION` jobs |
| `GET` | `/v1/admin/billing/jobs/{id}` | `admin` or `reviewer` | Single job inspection including `fencing_token` & lease state |
| `POST` | `/v1/admin/billing/jobs/{id}/retry` | `admin` only | Enqueues retry **only** if not `SUCCEEDED` or `AWAITING_RECONCILIATION` (`ErrCycleSettledOrActive` if already paid/pending) |
| `GET` | `/v1/admin/billing/health` | `admin` or `reviewer` | Queue depth gauges + expired lease counts |
| `GET` | `/v1/admin/billing/reconciliation` | `admin` or `reviewer` | Verifies double-entry ledger reconciliation, paid-invoice backing, and zero duplicate cycle payments |
