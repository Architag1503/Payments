# Milestone 6 — Deployment & Rollback Guide

## 1. Deployment Order (Zero-Downtime Additive Rollout)

Migration `000017` is strictly additive (`ADD COLUMN IF NOT EXISTS`, `CREATE TABLE`, `ON CONFLICT DO NOTHING` system accounts). Safe deployment order across Docker Compose, Kubernetes/Helm ([values.yaml](file:///A:/GolangProjects/Payments/payments/deploy/helm/payments/values.yaml)), and Neon Serverless PostgreSQL:

1. **Apply Wallet Database Migration `000017`**:
   ```powershell
   # Uses WALLET_MIGRATION_DATABASE_URL (wallet_owner direct connection) on Neon,
   # or wallet_owner DSN on local Postgres.
   go run ./cmd/wallet -migrate
   go run ./cmd/wallet -verify-db
   ```
   Verify `schema_migrations` version is `17` with `dirty = false`.
2. **Deploy New Container Images in Order**:
   - `wallet` (starts exposing `/v1/escrows/*`, `/v1/split-configs/*`, `/v1/beneficiaries/*`, `/v1/payouts/*`, `/v1/admin/escrow/*`, runs `escrow-worker` under `wallet-jobs` leader elector, and begins handling `"payout"`/`"refund"` NATS RPC callbacks).
   - `notification` & `webhook` (consume new `wallet.events.escrow.>`, `wallet.events.split.>`, `wallet.events.payout.>` subjects on the existing `WALLET` JetStream stream).
   - `gateway` (enables edge routing, JWT auth, and per-user rate limits for Milestone 6 `/v1/*` paths).
3. **Reload Prometheus Rules**:
   Include [alerts-escrow.yml](file:///A:/GolangProjects/Payments/payments/deploy/prometheus/alerts-escrow.yml) alongside [prometheus.yml](file:///A:/GolangProjects/Payments/payments/deploy/prometheus/prometheus.yml).
4. **Post-Deploy Verification**:
   - Run ops reconciliation: `POST /v1/admin/escrow/reconcile` (`0` discrepancies).
   - Verify `paynest_escrow_held_minor`, `paynest_payouts_pending`, and `job_runs_total{job="escrow-worker"}`.

---

## 2. Rollback Procedures

### A. Application Rollback (Safe Immediate Action)
If issues appear in Milestone 6 endpoints or workers **after financial transactions have occurred**:
1. Drain and roll back application deployments (`gateway`, `webhook`, `notification`, `wallet`) to the previous Milestone 5 image.
2. **Do NOT run down-migration `000017.down.sql`** if any live escrow holds, releases, refunds, or payouts were posted — ledger `entries` & `transactions` still reference those financial records cleanly and keeping schema version `17` prevents data loss.
3. Because migration `000017` is additive on existing Milestone 1–5 tables (`providers`, `payment_links`, `payments`), Milestone 5 binaries continue operating seamlessly against schema `17`.

### B. Full Schema Rollback (Pre-Traffic / Clean Sandbox Reset Only)
Only when zero escrow/payout records exist in production (or on disposable dev/staging DBs):
```powershell
migrate -path db/wallet/migrations -database "$WALLET_MIGRATION_DATABASE_URL" down 1
```
[000017_escrow_split_payments.down.sql](file:///A:/GolangProjects/Payments/payments/db/wallet/migrations/000017_escrow_split_payments.down.sql) cleanly reverses system accounts, capability columns, `payment_links`/`payments` additions, and drops the 12 M6 tables in dependency order without affecting Milestones 1–5 tables.
