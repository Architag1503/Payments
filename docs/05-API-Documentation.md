# 05 — API Documentation

All external traffic enters through `gateway` (`http://localhost:8080`). Money amounts are integers in minor units (e.g., `1500` = `$15.00` USD). Mutating endpoints accept/require an `Idempotency-Key` header.

## Public Authentication Routes (IP rate-limited)
- `POST /v1/auth/register` — `{"email", "password"}` -> `201 Created`
- `POST /v1/auth/login` — `{"email", "password"}` -> `200 OK` (`access_token`, `refresh_token`)
- `POST /v1/auth/refresh` — `{"refresh_token"}` -> `200 OK` (rotates refresh token; revokes family on reuse)

## Authenticated User Routes (`Authorization: Bearer <jwt>`, User rate-limited)
- `POST /v1/auth/logout` — Revokes refresh token family.
- `POST /v1/wallets` — `{"currency":"USD"}` -> `201 Created` (one wallet per `(user_id, currency)`).
- `GET /v1/wallets/{id}` — Fetch owned wallet metadata (routed to `wallet` gRPC).
- `GET /v1/wallets/{id}/balance` — Fetch current derived balance (routed to `wallet` gRPC).
- `POST /v1/wallets/{id}/deposits` — `{"amount": 5000, "currency": "USD"}` (`Idempotency-Key`) -> `201 Created`.
- `GET /v1/wallets/{id}/statement.csv?from=YYYY-MM-DD&to=YYYY-MM-DD` — Streams CSV statement (proxied to `wallet` HTTP, `60s` timeout, dedicated `DBReportConns` pool).
- `POST /v1/fx/quotes` — `{"from":"USD","to":"EUR","sell_amount":10000}` or `"buy_amount"` -> `201 Created`.
- `POST /v1/fx/conversions` — `{"quote_id":"..."}` (`Idempotency-Key`) -> `201 Created` (4-entry ledger posting + fee).
- `POST /v1/transfers` — `{"from":"...","to":"...","amount":1500,"currency":"USD"}` (`Idempotency-Key`) -> `202 Accepted` with `Location: /v1/transfers/{id}`.
- `GET /v1/transfers/{id}` — Poll saga status (`pending`, `in_review`, `completed`, `reversed`, `failed`).
- `POST /v1/webhooks/endpoints` — `{"url":"...","event_types":[...]}` -> `201 Created` (returns signing secret).
- `GET /v1/webhooks/endpoints` / `DELETE /v1/webhooks/endpoints/{id}` — Manage subscriptions.
- `GET /v1/webhooks/deliveries?endpoint=...` — Inspect delivery attempts.
- `POST /v1/webhooks/deliveries/{id}/replay` — Re-enqueue a failed/past delivery.

### Milestone 3: Payment Links, Checkout & Reporting
- `POST /v1/payment-links`, `GET /v1/payment-links`, `GET /v1/payment-links/{id}`, `PATCH /v1/payment-links/{id}`, `POST /v1/payment-links/{id}/deactivate`, `GET /v1/payment-links/{id}/payments` — Merchant Payment Link lifecycle.
- `POST /v1/checkout/sessions`, `GET /v1/checkout/sessions/{id}`, `GET /v1/checkout/tokens/{token}`, `POST /v1/checkout/sessions/{id}/pay`, `POST /v1/checkout/tokens/{token}/pay` — Checkout session & atomic wallet / sandbox execution.
- `GET /pay/{public_id}`, `GET /checkout/{session_token}` — Public lightweight Go server-rendered Hosted Checkout pages.
- `GET /v1/payments`, `GET /v1/payments/{id}`, `GET /v1/payments/{id}/receipt`, `POST /v1/payments/{id}/verify`, `GET /v1/payments/report.csv`, `GET /v1/analytics/payments` — Payment details, receipts, verification, CSV export & analytics.
- `POST /v1/webhooks/providers/{provider}` — Signed inbound provider webhook ingestion (no JWT; cryptographic signature required).
- `GET /v1/webhooks/provider-events`, `POST /v1/webhooks/provider-events/{id}/replay` — Inbound provider webhook log & DLQ replay (`reviewer` role).

## Internal mTLS Routes (Never routed by Gateway)
- `auth:9082` — `GET /internal/users/{id}` (`mtls.Allow("notification")`) returns user email.
- `transfer:9083` — `POST /internal/transfers/{id}/approve` & `/reject` (`mtls.Allow("ops")` + JWT with `reviewer` role, recorded to `audit_log`).
- `wallet:9091` — `GET /internal/reports/trial-balance.csv?as_of=...` and `/debug/pprof/` (`mtls.Allow("ops")`).
- `gateway:9088` — `/debug/pprof/` (`mtls.Allow("ops")`).

## Standard Error Shape
All errors return structured JSON from `internal/platform/httpx/errors.go`:
```json
{
  "error": {
    "code": "validation|not_found|conflict|rule|unauthenticated|forbidden|rate_limited|internal",
    "message": "human-readable description",
    "request_id": "..."
  }
}
```
