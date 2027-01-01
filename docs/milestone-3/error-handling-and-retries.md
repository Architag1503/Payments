# Error Handling, Idempotency & Retries

## 1. Structured API Errors
All services return `httpx` JSON error envelopes:
- `400 bad_request` / `idempotency_key_required`
- `401 unauthenticated` / `invalid_webhook_signature` / `webhook_replay_rejected`
- `403 forbidden`
- `404 not_found` / `unknown_provider`
- `409 conflict` / `request_in_progress`
- `422 invalid_input` / `insufficient_funds` / `wallet_frozen` / `currency_mismatch` / `payment_link_expired` / `payment_link_inactive` / `checkout_session_expired` / `checkout_session_inactive` / `payment_method_not_allowed` / `amount_mismatch` / `idempotency_key_reused`

## 2. Database Transaction Retries
Wallet ledger operations run through `wallet.Store.RunTx` -> `postgres.Retry`, automatically retrying PostgreSQL serialization (`40001`) and deadlock (`40P01`) errors cleanly.

## 3. External Provider Retries & Attempt Logs
- Only idempotent / safe calls (`CreateCheckoutSession`, `VerifyPayment`) retry via `provider.ExecuteWithPolicy`.
- Non-retryable declines fail immediately without spurious retries.
- Timeouts (`context.DeadlineExceeded`, `ErrProviderTimeout`) retry up to `MaxAttempts` with backoff, logging every attempt into append-only `provider_attempts` (`attempt_number`, `status`, `error_code`, `latency_ms`).

## 4. Webhook Delivery & Worker Recovery
- Outbound merchant webhooks retry over `webhook.Schedule` (`5s -> 5m -> 30m -> 2h -> 5h -> 10h -> 10h`) with random jitter and SSRF protection in production.
- Inbound provider webhooks persist in `webhook.provider_webhook_events`, retry transient `wallet` NATS RPC errors cleanly, move permanent/exhausted errors to `dead_letter`, and support operator replay via `POST /v1/webhooks/provider-events/{id}/replay`.
- Overdue active links, expired open checkout sessions, and stale open external payments (> `WALLET_STALE_PAYMENT_TIMEOUT`, default `15m`) are swept safely by the leader-elected `checkout-expire` job (`internal/checkout/reporting.go`), which first calls `FetchPayment`/`VerifyPayment` before expiring any settled external payment.
