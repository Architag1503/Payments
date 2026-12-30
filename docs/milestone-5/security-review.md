# Security & Financial Integrity Review

## 1. Authentication, RBAC & Tenant Isolation

- **Gateway Perimeter (`cmd/gateway`)**: Every `/v1/subscription-plans*`, `/v1/subscriptions*`, `/v1/invoices*`, `/v1/payment-authorizations*`, `/v1/retry-policies*`, `/v1/billing*`, and `/v1/admin/billing*` route is proxied exclusively via authenticated gateway routes (Ed25519 JWT validation + rate limiting). Unauthenticated callers receive `401 Unauthorized`.
- **Role Enforcement (`internal/subscription/http.go`)**:
  - `requireOps := authn.RequireAnyRole("admin", "reviewer")` protects read-only operational endpoints (`/v1/admin/billing/jobs`, `/health`, `/reconciliation`).
  - `requireAdmin := authn.RequireRole("admin")` restricts state-mutating operator controls (`/v1/admin/billing/jobs/{id}/retry`) and `platform_default` retry policies. Verified in `TestGateway` and `TestMilestone5ScenariosGHI_CancelProrationCatchupAndSecurityRBAC` (`403 Forbidden` for merchant/customer callers).
- **Merchant & Customer Isolation**:
  - All plan, authorization, subscription, invoice, billing cycle, and attempt queries filter by caller identity unless `isOps` (`admin`/`reviewer`).
  - Cross-merchant access attempts return domain `404 Not Found` (`ErrPlanNotFound`, `ErrSubscriptionNotFound`, `ErrInvoiceNotFound`, `ErrAuthorizationNotFound`) to prevent resource ID enumeration.
  - Merchants cannot grant themselves recurring permissions over another merchant's wallet or void another merchant's invoice.

## 2. Mandate Consent & Credential Protection

- **Strict Recurring Authorization Check**: One-time payment authorizations (`consent_scope="one_time"`, `recurring_authorized=false`) are rejected at subscription creation (`ErrRecurringNotAuthorized`) and re-checked inside `collector.go` prior to every charge.
- **No Raw Card / PAN / Secret Storage (`rejectRawCredentials`)**: Input validation rejects 13–19 digit PAN patterns and secret keys (`cvv`, `cvc`, `card_number`, `private_key`, `api_secret`) across `provider_token_ref` and `metadata`.
- **Provider Secret Isolation**: Adapters receive sandbox/provider credentials solely through process environment injection; no API response returns credentials.

## 3. Financial Immutability & Least-Privilege PostgreSQL Roles

- Runtime DB role `wallet_app` cannot modify `invoice_line_items`, `billing_attempts`, `subscription_events`, `routing_decisions`, `entries`, or `transactions` (`REVOKE UPDATE, DELETE` -> enforced by PostgreSQL `SQLSTATE 42501`, verified on live Neon).
- DB trigger `enforce_invoice_immutability` prevents mutation of finalized `PAID` invoice amounts, snapshots, and currency even from `wallet_app`.
- Webhook signatures from external PSPs continue passing `cmd/webhook` HMAC/signature verification and database deduplication before dispatching NATS events into `checkout.HandleProviderEvent`.
- Administrative retry (`POST /v1/admin/billing/jobs/{id}/retry`) cannot duplicate a paid cycle or bypass an `AMBIGUOUS_PENDING` hold.
