# Webhooks & Domain Events

## 1. Transactional Outbox Events (`WALLET` Stream)
All payment and payment-link events commit inside the same PostgreSQL transaction as business & ledger state mutations (`wallet.outbox`), and are published asynchronously by `outbox.Relay` with `Nats-Msg-Id = event_id`:

| Event Type | NATS Subject | Consumer(s) |
|---|---|---|
| `wallet.payment_link.created.v1` | `wallet.events.payment_link.created.v1` | `webhook` FanOut |
| `wallet.payment_link.deactivated.v1` | `wallet.events.payment_link.deactivated.v1` | `webhook` FanOut |
| `wallet.payment_link.expired.v1` | `wallet.events.payment_link.expired.v1` | `webhook` FanOut |
| `wallet.payment.created.v1` | `wallet.events.payment.created.v1` | `webhook` FanOut |
| `wallet.payment.succeeded.v1` | `wallet.events.payment.succeeded.v1` | `webhook` FanOut, `notification` |
| `wallet.payment.failed.v1` | `wallet.events.payment.failed.v1` | `webhook` FanOut, `notification` |
| `wallet.payment.expired.v1` | `wallet.events.payment.expired.v1` | `webhook` FanOut |
| `wallet.payment.cancelled.v1` | `wallet.events.payment.cancelled.v1` | `webhook` FanOut |

## 2. Outbound Merchant Webhook Delivery
- `internal/webhook/fanout.go` subscribes durably (`webhook-wallet`) to `WALLET` (`wallet.events.payment.>`, `wallet.events.payment_link.>`) alongside `TRANSFER`.
- Payloads target `MerchantID` endpoints matching `event_types` via `UNIQUE (endpoint_id, event_id)` deduplication.
- Signed with Standard Webhooks HMAC-SHA256 headers (`Webhook-Id`, `Webhook-Timestamp`, `Webhook-Signature`) and SSRF-safe dialer in production.

## 3. Inbound Provider Webhooks
1. `POST /v1/webhooks/providers/{provider}` is proxied by Gateway to `webhook`.
2. Signature & 5-minute timestamp replay window are verified against the raw request body (`internal/webhook/provider_inbound.go`). Unsigned/forged requests return `401`.
3. Verified events insert atomically into `webhook.provider_webhook_events` (`UNIQUE (provider, provider_event_id)`). Duplicates return `200 duplicate: true` immediately.
4. `ProviderWorker` claims due events with `FOR UPDATE SKIP LOCKED`, dispatches over NATS queue-group RPC (`wallet.internal.provider_events.v1`) to `wallet`'s checkout handler, retries transient failures with jittered backoff, and moves permanent/exhausted errors to `dead_letter`.
5. Operators with the `reviewer` JWT role can inspect events (`GET /v1/webhooks/provider-events`) and trigger replay (`POST /v1/webhooks/provider-events/{id}/replay`).
