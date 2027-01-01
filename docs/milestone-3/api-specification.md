# Milestone 3: API Specification

All external routes enter through the Paynest Gateway (`http://localhost:8080`). Consistent with existing `/v1/*` endpoints, all monetary amounts are integer minor units (`int64`), and mutating payment operations enforce `Idempotency-Key` headers.

OpenAPI 3.1 contract: [`api/openapi-milestone3.yaml`](../../api/openapi-milestone3.yaml)  
REST Client examples: [`api/payment-links.http`](../../api/payment-links.http)

---

## 1. Merchant Payment Links API (`Authorization: Bearer <jwt>`)

| Method & Path | Purpose | Headers | Responses |
|---|---|---|---|
| `POST /v1/payment-links` | Create Payment Link | `Idempotency-Key` (req) | `201 Created` (`Location`), `400`, `401`, `422` |
| `GET /v1/payment-links` | List merchant links (`?status=&currency=&cursor=&limit=`) | — | `200 OK` |
| `GET /v1/payment-links/{id}` | Retrieve owned link (`404` for other tenants) | — | `200 OK`, `404` |
| `PATCH /v1/payment-links/{id}` | Update permitted metadata (`title`, `description`, `customer_email`, `customer_name`, `metadata`, `expires_at`) on `active` link | — | `200 OK`, `404`, `422` |
| `POST /v1/payment-links/{id}/deactivate` | Revoke active link & cancel open checkout sessions | — | `200 OK`, `404`, `422` |
| `GET /v1/payment-links/{id}/payments` | List payment attempts linked to `{id}` | — | `200 OK`, `404` |

### Request Example: Create Payment Link (`INR 2,500.00`)
```json
{
  "amount": 250000,
  "currency": "INR",
  "title": "Paynest Pro Subscription",
  "description": "Annual merchant plan",
  "reusable": false,
  "allowed_methods": ["paynest_wallet", "sandbox_card", "sandbox_upi"],
  "expires_at": "2027-01-15T12:00:00Z",
  "metadata": {"invoice_ref": "INV-2026-001"}
}
```

---

## 2. Checkout Sessions & Hosted Checkout

| Method & Path | Auth | Purpose | Responses |
|---|---|---|---|
| `POST /v1/checkout/sessions` | Optional JWT (`payment_link_public_id` works publicly; `payment_link_id` UUID requires link owner JWT) | Create Checkout Session; persists SHA-256 `token_hash` only | `201 Created` (`Location`), `404`, `422` |
| `GET /v1/checkout/sessions/{id}` | Required JWT (merchant or customer) | Fetch session + latest payment | `200 OK`, `404` |
| `GET /v1/checkout/tokens/{token}` | Public (token is 256-bit capability secret) | Fetch sanitized session view for hosted checkout | `200 OK`, `404` |
| `POST /v1/checkout/sessions/{id}/pay` | **Required JWT** for `paynest_wallet`; optional for external provider | Execute payment (`Idempotency-Key` required) | `200 OK` (settled), `202 Accepted` (pending action), `401`, `409`, `422` |
| `POST /v1/checkout/tokens/{token}/pay` | **Required JWT** for `paynest_wallet`; optional for external provider | Execute payment by checkout session token (`Idempotency-Key` required) | `200 OK`, `202 Accepted`, `401`, `409`, `422` |
| `GET /pay/{public_id}` | Public (IP rate-limited) | Opens session & HTTP `303` redirects to `/checkout/{session_token}` | `303`, `404` |
| `GET /checkout/{session_token}` | Public (IP rate-limited) | Lightweight Go HTML hosted checkout page (script-free CSP) | `200 text/html`, `404` |
| `POST /checkout/{session_token}/pay` | CSRF token + browser form POST | Submits wallet or sandbox payment from hosted HTML UI | `303`, `403`, `404` |
| `GET /checkout/sandbox/{provider_ref}` | Public | Sandbox simulated gateway authorization screen | `200 text/html` |
| `POST /checkout/sandbox/{provider_ref}/complete` | CSRF token | Server-side verification trigger for sandbox outcome | `303`, `403` |

---

## 3. Payments, Receipts & Analytics (`Authorization: Bearer <jwt>`)

| Method & Path | Purpose | Responses |
|---|---|---|
| `GET /v1/payments` | List & filter (`?status=&currency=&payment_method=&payment_link_id=&from=&to=&cursor=&limit=`) | `200 OK` |
| `GET /v1/payments/report.csv` | Formula-safe CSV export matching same filters | `200 text/csv` |
| `GET /v1/payments/{id}` | Retrieve payment, `state_events`, and `provider_attempts` | `200 OK`, `404` |
| `GET /v1/payments/{id}/receipt` | Structured receipt (auto-archives private JSON receipt into Neon `payment-assets` when configured) | `200 OK`, `404`, `422` |
| `POST /v1/payments/{id}/verify` | Trigger explicit server-side provider verification | `200 OK`, `404` |
| `GET /v1/analytics/payments` | SQL aggregated counts, per-currency totals, method breakdown & daily series (`?from=&to=`) | `200 OK` |

---

## 4. Provider Webhooks (`webhook` Service)

| Method & Path | Auth | Purpose |
|---|---|---|
| `POST /v1/webhooks/providers/{provider}` | Provider HMAC signature + 5m timestamp check (no JWT) | Ingest, verify, deduplicate `(provider, provider_event_id)`, enqueue async settlement (`202` new / `200` dup / `401` invalid sig) |
| `GET /v1/webhooks/provider-events` | JWT with `reviewer` role (`?provider=&status=&limit=`) | Inspect inbound provider webhook log & `dead_letter` queue |
| `POST /v1/webhooks/provider-events/{id}/replay` | JWT with `reviewer` role | Reset & re-queue failed/dead-letter provider webhook event |
