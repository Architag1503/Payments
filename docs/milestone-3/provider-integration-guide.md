# Payment Provider Integration Guide

## Provider Interface (`internal/provider/provider.go`)
Every external PSP integrates through `provider.PaymentProvider`:
- `Name() string`
- `SupportedMethods() []string`
- `SupportedCurrencies() []string`
- `CreateCheckoutSession(ctx, CreateCheckoutRequest) (CheckoutResult, error)`
- `VerifyPayment(ctx, VerifyRequest) (PaymentStatusResult, error)`
- `FetchPayment(ctx, providerRef) (PaymentStatusResult, error)`
- `VerifyWebhookSignature(headers, body, now) (WebhookEvent, error)`
- `RefundPayment(ctx, RefundRequest) (RefundResult, error)`

Calls run through `provider.ExecuteWithPolicy`, applying per-attempt timeouts and bounded retries for retryable failures (`ErrProviderTimeout`, `ErrProviderTransient`, `context.DeadlineExceeded`), while recording latency and outcome codes into `provider_attempts`.

## Deterministic Sandbox Provider (`internal/provider/sandbox`)
Sandbox supports `sandbox_card` and `sandbox_upi` in `INR`, `USD`, `EUR`, `GBP`, `JPY` without moving real money. Scenarios supported deterministically:
- `pending` *(default)*: returns `PENDING` with `ActionURL = /checkout/sandbox/sbx_<payment_id>`, awaiting verification or signed webhook.
- `success`: settles synchronously in sandbox mode.
- `fail`: declines with normalized `sandbox_declined`.
- `timeout`: triggers caller deadline / bounded retry logging (`status = 'timeout'` in `provider_attempts`).

Sandbox webhooks use HMAC-SHA256 headers (`Webhook-Id`, `Webhook-Timestamp`, `Webhook-Signature`) checked in constant time with a 5-minute replay window.

## Adding a Production Provider (Manual Setup Required)
No live PSP credentials exist in the repository; do not fabricate live gateway keys. To enable a real gateway (e.g., Stripe Checkout or Razorpay):
1. Implement `provider.PaymentProvider` under `internal/provider/<name>/`.
2. Verify inbound webhooks strictly via the vendor's official header & HMAC/Ed25519 library in `VerifyWebhookSignature`.
3. Add provider API keys and webhook signing secrets via `.env` (dev) or Kubernetes Secrets (prod) — never commit secrets.
4. Register the adapter in `cmd/wallet/main.go` and `cmd/webhook/main.go`, and disable `SANDBOX_PROVIDER_ENABLED` (`APP_ENV=production` disables sandbox by default).
