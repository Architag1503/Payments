# Milestone 6 — Manual Configuration, Secrets & Compliance Inputs

All configuration templates live in [.env.example](file:///A:/GolangProjects/Payments/payments/.env.example) and [cmd/wallet/config.go](file:///A:/GolangProjects/Payments/payments/cmd/wallet/config.go). **Never commit actual API keys, webhook secrets, or database passwords.**

---

## 1. Environment Variables by Environment

### A. Local Development & Docker Compose
- `WALLET_DATABASE_URL` — local `wallet_app` PostgreSQL DSN (Docker Compose Postgres 17).
- `WALLET_ESCROW_WORKER_EVERY` — escrow expiration & payout recovery interval (default `1m`; `docker-compose.yml` sets `15s`).
- `WALLET_ESCROW_LEASE_TTL` — fencing lease TTL per claimed payout instruction (default `30s`, minimum `5s`).
- `SANDBOX_PROVIDER_ENABLED=true` / `SANDBOX_MULTI_PROVIDER_ENABLED=true` — activates deterministic sandbox adapters (`sandbox`, `sandbox_a`, `sandbox_b`, `sandbox_c`).

### B. Sandbox Integration (Local or Neon)
- `WALLET_MIGRATION_DATABASE_URL` — direct unpooled `wallet_owner` Neon DSN (required for `000017` DDL migrations).
- `WALLET_DIRECT_DATABASE_URL` — direct unpooled `wallet_app` DSN (auto-derived from `-pooler` Neon DSNs for advisory locks & outbox listen/notify).
- `SANDBOX_WEBHOOK_SECRET`, `SANDBOX_A_WEBHOOK_SECRET`, `SANDBOX_B_WEBHOOK_SECRET`, `SANDBOX_C_WEBHOOK_SECRET` — HMAC secrets shared between `wallet` and `webhook` services.

### C. Production (Placeholders Only — Inject via Secret Manager)
- `APP_ENV=production` (`SANDBOX_PROVIDER_ENABLED=false`, `SANDBOX_MULTI_PROVIDER_ENABLED=false`).
- Provider credentials (future live adapters — **never stored in DB or `.env`**; supply via Kubernetes SealedSecrets / Vault / AWS Secrets Manager):
  - `PROVIDER_RAZORPAY_KEY_ID`, `PROVIDER_RAZORPAY_KEY_SECRET`, `PROVIDER_RAZORPAY_WEBHOOK_SECRET`
  - `PROVIDER_STRIPE_SECRET_KEY`, `PROVIDER_STRIPE_WEBHOOK_SECRET`
- Operational Webhook Endpoints:
  - Sandbox webhook URL: `https://<sandbox-gateway>/v1/webhooks/providers/{provider}`
  - Production webhook URL: `https://<prod-gateway>/v1/webhooks/providers/{provider}`

---

## 2. Manual Provider & Operational Activation Checklist

| Area | Manual Action Needed Before Non-Sandbox Testing | Impact Until Completed |
|---|---|---|
| **PSP Split / Route Product Approval** | Enable Marketplace / Route (Razorpay) or Connect (Stripe) on PSP merchant dashboard with KYC/business onboarding | Only `sandbox_*` split settlements & payouts can be tested |
| **Delayed Capture / Auth Settings** | Confirm card acquiring supports manual capture & know exact issuer authorization expiry window (commonly 5–7 days) | `provider_auth_hold` works only against `sandbox_a` / `sandbox_b` |
| **Payout Rails & Beneficiary KYC** | Enable bank/UPI payout rails, whitelist egress IPs/funding accounts, and verify live beneficiary KYC webhook flow | External bank transfers are simulated safely via `sandbox_a` |
| **Provider Fees & Settlement Timing** | Configure merchant split fee policy (`platform_fee_bps` / `platform_fee_fixed_minor`) in `split_configurations` per legal contract | Fees remain `0` unless explicitly configured per split config |
| **Escrow Expiry, Refund & Dispute Policies** | Set default `expires_at` SLA (default 7 days), dispute reviewer RBAC role assignments (`admin`/`reviewer`), and refund windows | Defaults apply unless caller specifies per-arrangement `expires_at` |
| **Alert Routing** | Connect Prometheus Alertmanager to PagerDuty/Slack for alerts in [alerts-escrow.yml](file:///A:/GolangProjects/Payments/payments/deploy/prometheus/alerts-escrow.yml) | Alerts fire inside Prometheus only |
| **Legal & Regulatory Compliance** | Legal sign-off on custody model, nodal/escrow partner terms, tax withholding (TDS/1099-K), and customer disclosures | **Real-money escrow or multi-party disbursement is strictly blocked** |
