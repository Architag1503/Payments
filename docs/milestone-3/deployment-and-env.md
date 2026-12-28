# Deployment & Environment Configuration

Milestone 3 preserves full parity between **local Docker PostgreSQL** (`DATABASE_PROVIDER=local`) and **Neon PostgreSQL** (`DATABASE_PROVIDER=neon`).

## Environment Variables (Non-Secret Names & Purposes)

| Variable | Service | Default | Purpose |
|---|---|---|---|
| `WALLET_PUBLIC_BASE_URL` | `wallet` | `http://localhost:8080` | External gateway origin used in `public_url` & `checkout_url` |
| `WALLET_CHECKOUT_SESSION_TTL` | `wallet` | `30m` | Maximum lifetime of newly opened Checkout Sessions (clamped to link `expires_at`) |
| `WALLET_STALE_PAYMENT_TIMEOUT` | `wallet` | `15m` | Threshold after which open external payments are re-verified or expired |
| `WALLET_CHECKOUT_EXPIRE_EVERY` | `wallet` | `1m` | Schedule interval for leader-elected `checkout-expire` background job |
| `WALLET_AUTH_URL` | `wallet` | `http://localhost:8082` | Optional `auth` HTTP URL enabling hosted HTML Paynest Wallet sign-in |
| `WALLET_CHECKOUT_CSRF_KEY` | `wallet` | random in dev | Optional HMAC key for hosted checkout form CSRF tokens across multi-replica pods |
| `SANDBOX_PROVIDER_ENABLED` | `wallet`, `webhook` | `true` (`development`), `false` (`production`) | Registers deterministic Sandbox provider (`sandbox_card`, `sandbox_upi`) |
| `SANDBOX_WEBHOOK_SECRET` | `wallet`, `webhook` | dev default in non-prod | `whsec_...` Base64 HMAC secret shared for signed Sandbox webhook callbacks |

## Neon vs. Local Migrations & Roles
- **Migrations (`000012`–`000013` in `wallet`, `000002` in `webhook`):** Execute strictly via direct unpooled `*_MIGRATION_DATABASE_URL` (`<svc>_owner`) — never through Neon `-pooler`.
- **Runtime Queries:** Execute via pooled `<svc>_DATABASE_URL` (`<svc>_app`), where least-privilege grants forbid `UPDATE` / `DELETE` on ledger (`transactions`, `entries`) and audit tables (`payment_state_events`, `provider_attempts`).
- **Leader Election & Outbox Listeners:** `jobs.Elector` (`reconcile`, `checkout-expire`) and `outbox.Relay` continue using `DirectURL` (direct unpooled Neon endpoint).
- **Analytics Isolation:** Merchant dashboard analytics & CSV exports run on `wallet`'s isolated `WALLET_DB_REPORT_CONNS` bulkhead pool so reporting never starves payment transactions.
