# Manual Configuration Checklist — Milestone 4

Use this checklist before promoting Milestone 4 to staging or production.

---

## 1. Database Migrations (Local & Neon)

- [ ] **Local PostgreSQL (`DATABASE_PROVIDER=local`):**
  - `go run ./cmd/auth -migrate` (reaches `schema_version = 4`)
  - `go run ./cmd/wallet -migrate` (reaches `schema_version = 14`)
- [ ] **Neon Lakebase PostgreSQL (`DATABASE_PROVIDER=neon`):**
  - Verify `AUTH_MIGRATION_DATABASE_URL` and `WALLET_MIGRATION_DATABASE_URL` use the **direct** (unpooled, non-`-pooler`) endpoint and `*_owner` roles.
  - Run `go run ./cmd/auth -migrate` (`schema_version = 4`, `dirty = false`)
  - Run `go run ./cmd/wallet -migrate` (`schema_version = 14`, `dirty = false`)
  - Verify runtime `*_DATABASE_URL` uses the **pooled** (`-pooler`) endpoint and least-privilege `*_app` roles.
  - Run `go run ./cmd/wallet -verify-db` and `go run ./cmd/auth -verify-db` (`ssl_in_use = true`).

---

## 2. Role-Based Access Control (RBAC)

- [ ] Grant `admin` role strictly via privileged DBA/owner SQL (never exposed via public API, since `auth_app` lacks `UPDATE` on `users`):
  ```sql
  -- Run as auth_owner / neondb_owner on the auth database:
  UPDATE users
  SET roles = array_append(roles, 'admin')
  WHERE email = 'ops-admin@example.com'
    AND NOT ('admin' = ANY(roles));
  ```
- [ ] Verify the user refreshes or logs in again via `POST /v1/auth/login` so their Ed25519 JWT includes `"roles": ["admin"]`.
- [ ] Verify read-only operators hold `reviewer` role (`ARRAY['reviewer']`).

---

## 3. Environment & Sandbox Safety

- [ ] In **production** (`APP_ENV=production`):
  - Confirm `SANDBOX_PROVIDER_ENABLED=false` and `SANDBOX_MULTI_PROVIDER_ENABLED=false`.
  - Set `ROUTING_ALLOW_MERCHANT_POLICIES` (`true` or `false` per platform governance).
  - Inject real production provider secrets via Kubernetes Secrets / secret manager (never commit `.env` or raw secrets).
- [ ] In **development / local staging** (`APP_ENV=development`):
  - Confirm `SANDBOX_PROVIDER_ENABLED=true` and `SANDBOX_MULTI_PROVIDER_ENABLED=true` across both `wallet` and `webhook` services.
  - Confirm `SANDBOX_WEBHOOK_SECRET` and `SANDBOX_*_WEBHOOK_SECRET` match between `wallet` and `webhook` (or omit both so deterministic `DevWebhookSecret` defaults align automatically).

---

## 4. Provider Capabilities, Fees & Policies

- [ ] Verify registered providers appear via `GET /v1/providers` with accurate currencies, methods, regions, min/max amounts, and `capacity_per_minute`.
- [ ] Supply **verified commercial or explicitly approved test fee schedules** via `POST /v1/providers/{id}/fee-schedules` before activating any `cost` routing policy.
- [ ] Configure provider circuit-breaker thresholds (`PUT /v1/providers/{id}/circuit-breaker`) adhering to anti-flapping bounds (`failure_threshold >= 2`, `open_duration >= 5s`, `half_open_max_probes <= 10`).
- [ ] Bind merchant sub-accounts (`POST /v1/providers/{id}/accounts`) for any provider where `merchant_account_required = true`.
- [ ] Create and activate a `platform_default` routing policy (`POST /v1/routing/policies`) with `enable_failover: true` and `max_failover_attempts: 2`.

---

## 5. Observability & Alerts

- [ ] Confirm Prometheus scrapes `/metrics` on `wallet` (`:8081`) and `gateway` (`:9080`) and loads `deploy/prometheus/alerts-routing.yml`.
- [ ] Confirm Grafana loads the updated `Payments` dashboard (`deploy/grafana/dashboards/payments.json`) displaying routed provider distribution, P95 provider latency, and circuit-breaker states.
