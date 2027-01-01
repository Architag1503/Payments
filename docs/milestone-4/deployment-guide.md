# Milestone 4 Deployment Guide

## 1. Docker Compose (Local Development & Full 6-Service Verification)

### Configuration Updates
- [`docker-compose.yml`](../../docker-compose.yml) sets:
  - `SANDBOX_PROVIDER_ENABLED: "true"` and `SANDBOX_MULTI_PROVIDER_ENABLED: "true"` on both `wallet` and `webhook`
  - `ROUTING_ALLOW_MERCHANT_POLICIES: "true"` and `WALLET_ROUTING_SNAPSHOT_EVERY: 15s` on `wallet`
  - Mounts `./deploy/prometheus/alerts-routing.yml` into `prometheus`
- [`.env.example`](../../.env.example) documents all Milestone 4 environment variables (`SANDBOX_MULTI_PROVIDER_ENABLED`, `SANDBOX_*_WEBHOOK_SECRET`, `ROUTING_ALLOW_MERCHANT_POLICIES`, `WALLET_ROUTING_WINDOW`, `WALLET_ROUTING_SNAPSHOT_EVERY`).

### Startup & Migration Sequence
```powershell
# 1. Start core infrastructure (Postgres 17, Redis 8, NATS 2.11, Mailpit, Jaeger, Prometheus, Grafana)
docker compose up -d --wait

# 2. Apply migrations (Local Postgres)
$env:DATABASE_PROVIDER = "local"
go run ./cmd/auth -migrate
go run ./cmd/wallet -migrate
go run ./cmd/transfer -migrate
go run ./cmd/notification -migrate
go run ./cmd/webhook -migrate

# 3. Start all 6 Go microservices + automated migration containers
docker compose --profile app up -d --build --wait
```

---

## 2. Neon PostgreSQL Deployment

```powershell
# Run migrations against Neon direct unpooled owner DSNs
go run ./cmd/auth -migrate
go run ./cmd/wallet -migrate

# Verify runtime pooled connectivity across all services
go run ./cmd/wallet -verify-db
go run ./cmd/auth -verify-db
go run ./cmd/transfer -verify-db
go run ./cmd/notification -verify-db
go run ./cmd/webhook -verify-db
```

---

## 3. Kubernetes / Helm (`deploy/helm/payments`)

- [`deploy/helm/payments/values.yaml`](../../deploy/helm/payments/values.yaml) enforces **production safety defaults** (`SANDBOX_PROVIDER_ENABLED: "false"`, `SANDBOX_MULTI_PROVIDER_ENABLED: "false"`, `WALLET_ROUTING_WINDOW: "15m"`, `WALLET_ROUTING_SNAPSHOT_EVERY: "1m"`).
- [`deploy/helm/payments/values-kind.yaml`](../../deploy/helm/payments/values-kind.yaml) enables multi-provider sandbox testing in local kind (`APP_ENV: development`).
- Pre-upgrade `migrate-job.yaml` runs `-migrate` as `*_owner` before rolling out updated `wallet` and `auth` pods, ensuring schema `14` (`wallet`) and `4` (`auth`) exist before traffic shifts.

```bash
helm lint deploy/helm/payments -f deploy/helm/payments/values-kind.yaml --set image.tag=v1.4.0
helm upgrade --install payments deploy/helm/payments \
  -f deploy/helm/payments/values-kind.yaml --set image.tag=v1.4.0 --wait --timeout 5m
```
