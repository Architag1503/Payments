# Deployment & Configuration Guide

## 1. Environment Variables (`cmd/wallet` & `.env.example`)

| Variable | Local Default (`docker-compose.yml`) | Helm Production Default (`values.yaml`) | Purpose |
|---|---|---|---|
| `WALLET_BILLING_SCHEDULER_EVERY` | `15s` | `1m` | Leader-elected due discovery, lease recovery & batch processing cadence |
| `WALLET_BILLING_LEASE_TTL` | `30s` | `30s` | Worker lease TTL before crashed jobs become eligible for fenced reclaim |
| `SANDBOX_PROVIDER_ENABLED` | `true` (dev compose) | `"false"` | Controls sandbox PSP availability |
| `SANDBOX_MULTI_PROVIDER_ENABLED` | `true` (dev compose) | `"false"` | Registers multi-provider sandbox matrix (`sandbox_a`, `sandbox_b`, `sandbox_c`) |
| `DATABASE_PROVIDER` | `local` | `local` / `neon` | Selects local PostgreSQL or Neon TLS pooled + direct DSN resolution |

## 2. Database Migrations (Local PG & Neon)

Migrations `000015_subscriptions_recurring_billing` and `000016_provider_recurring_defaults` live under `db/wallet/migrations/`:

```powershell
# Local PostgreSQL
$env:DATABASE_PROVIDER = "local"
go -C payments run ./cmd/wallet -migrate

# Neon PostgreSQL (uses direct unpooled URL for transactional DDL)
$env:DATABASE_PROVIDER = "neon"
go -C payments run ./cmd/wallet -migrate
```

## 3. Kubernetes / Helm & Compose Validation

- Helm Chart: [deploy/helm/payments/values.yaml](file:///a:/GolangProjects/Payments/payments/deploy/helm/payments/values.yaml) configures `WALLET_BILLING_SCHEDULER_EVERY="1m"`, `WALLET_BILLING_LEASE_TTL="30s"`, and keeps sandbox adapters disabled cleanly.
- Docker Compose: [docker-compose.yml](file:///a:/GolangProjects/Payments/payments/docker-compose.yml) sets `WALLET_BILLING_SCHEDULER_EVERY=15s`, `WALLET_BILLING_LEASE_TTL=30s`, and mounts [alerts-billing.yml](file:///a:/GolangProjects/Payments/payments/deploy/prometheus/alerts-billing.yml) in Prometheus via [prometheus.yml](file:///a:/GolangProjects/Payments/payments/deploy/prometheus/prometheus.yml).
