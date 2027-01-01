# Recurring Payment Authorization & Consent Model

Paynest strictly separates **one-time checkout credentials** from **authorized recurring mandates**. Having an existing user account, wallet, or past one-time payment never grants permission for automated recurring debits.

## 1. Schema & Domain Rules (`payment_authorizations`)

Managed via `POST /v1/payment-authorizations`, `GET /v1/payment-authorizations`, `GET /v1/payment-authorizations/{id}`, and `POST /v1/payment-authorizations/{id}/revoke` (`internal/subscription/service.go`):

| Field | Enforcement | Purpose |
|---|---|---|
| `recurring_authorized` | Must be `true` to back subscriptions (`ErrRecurringNotAuthorized`) | Blocks reuse of one-time tokens for subscriptions |
| `consent_scope` | `'one_time'` or `'recurring_subscription'` | Cross-checked against `recurring_authorized` at creation & billing time |
| `payment_method` | `'card'`, `'upi'`, or `'paynest_wallet'` | Validated against provider capabilities (or owned wallet for auto-debit) |
| `provider_token_ref` | Non-secret mandate/token identifier | Required for non-wallet methods; validated by `rejectRawCredentials` |
| `wallet_id` | Payer wallet UUID (verified ownership & matching currency) | Required exclusively for `paynest_wallet` recurring auto-debit |
| `status` | `'active'`, `'revoked'`, `'expired'` | Re-validated inside `LockSubscriptionByID` before every charge attempt |

## 2. Sensitive Credential Rejection (`rejectRawCredentials`)

Both `CreateAuthorization` and metadata sanitization (`internal/subscription/helpers.go`) block storage of sensitive cardholder data:
- PAN-like 13–19 consecutive digit strings (Luhn-shaped / raw card sequences).
- Explicit CVV/CVC/secret/PIN keys (`cvv`, `cvc`, `card_number`, `private_key`, `api_secret`) in token refs or metadata values.

API responses (`Authorization` DTO) never expose raw secrets; only non-secret mandate references (`mandate_ref_...`) and ownership metadata are returned.

## 3. Re-Validation Before Every Recurring Debit

Inside `collector.go` (`Tx1`), `validateAuthorizationForRecurring` verifies against current wall/test clock (`now`):
1. Authorization exists and belongs to matching `(merchant_id, customer_id, currency)`.
2. `recurring_authorized == true` and `consent_scope == "recurring_subscription"`.
3. `status == "active"`, `revoked_at IS NULL`, and `expires_at` (if set) is strictly in the future.
4. For `paynest_wallet`: confirms wallet exists, is owned by `customer_id`, matches `currency`, and is not frozen.

If any authorization has been revoked (`status='revoked'`), expired, or downgraded to `one_time`, Paynest transitions the cycle directly to permanent authorization failure without contacting an external PSP, updates the subscription to `PAST_DUE`, and emits `wallet.invoice.payment_failed.v1` so the customer can re-authorize a valid method.
