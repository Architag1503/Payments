# Manual Configuration & Operational Checklist

Use this checklist before enabling subscription billing in any shared staging or production environment.

## 1. Database & Migration Verification

- [ ] Verify database connectivity mode (`DATABASE_PROVIDER=local` or `DATABASE_PROVIDER=neon`).
- [ ] Run migrations up to `wallet` schema version **16** (`000015_subscriptions_recurring_billing` + `000016_provider_recurring_defaults`):
  `go run ./cmd/wallet -migrate`
- [ ] Confirm `wallet_app` lacks `UPDATE` / `DELETE` privileges on `invoice_line_items`, `billing_attempts`, and `subscription_events`.
- [ ] Confirm `enforce_invoice_immutability` trigger exists on `invoices`.

## 2. Scheduler & Lease Configuration

- [ ] Configure `WALLET_BILLING_SCHEDULER_EVERY` (e.g., `15s` local/Compose, `1m` production Helm `values.yaml`).
- [ ] Configure `WALLET_BILLING_LEASE_TTL` (default `30s`) safely above normal synchronous PSP request timeouts.
- [ ] Ensure `WALLET_DIRECT_DATABASE_URL` is configured when using Neon pooled runtime URLs so `jobs.Elector` advisory locks execute over a direct session connection.

## 3. Provider Capabilities & Sandbox Isolation

- [ ] Confirm `SANDBOX_PROVIDER_ENABLED="false"` and `SANDBOX_MULTI_PROVIDER_ENABLED="false"` in production deployments (enabled only in dev/staging Compose).
- [ ] Verify `providers.supports_recurring` in Postgres accurately reflects contractual PSP recurring support before creating live mandates.
- [ ] Configure verified PSP merchant accounts (`POST /v1/providers/{id}/accounts`) and webhook signing secrets (`cmd/webhook`).

## 4. Retry Policy, Tax & Alerts

- [ ] Review seeded `default-dunning-schedule` intervals (`1d / 3d / 5d`) and override via `POST /v1/retry-policies` if commercial dunning policy differs.
- [ ] Configure verified merchant tax rates / external tax provider integration (`TaxCalculator`); do **not** invent statutory rates.
- [ ] Ensure Prometheus loads `deploy/prometheus/alerts-billing.yml` and Grafana imports updated `deploy/grafana/dashboards/payments.json`.
