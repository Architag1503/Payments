# Deployment & Rollback Guide (Local Docker PostgreSQL & Neon)

## 1. Deployment Sequence (Additive Zero-Downtime Rollout)
Migration `000020` ([000020_financial_intelligence.up.sql](file:///A:/GolangProjects/Payments/payments/db/wallet/migrations/000020_financial_intelligence.up.sql)) is 100% additive on existing tables and grants runtime permissions to `wallet_app`.

1. **Apply Migration `000020`**:
   ```powershell
   # Uses WALLET_MIGRATION_DATABASE_URL (wallet_owner direct connection)
   go run ./cmd/wallet -migrate
   go run ./cmd/wallet -verify-db
   ```
   Confirm `schema_migrations` version is `20` with `dirty = false`.
2. **Deploy Service Updates in Dependency Order**:
   - `wallet`: Enables `/v1/analytics/*`, `/v1/categories*`, `/v1/categorization/*`, `/v1/budgets*`, `/v1/savings-goals*`, `/v1/admin/analytics/*`, JetStream `StartConsumers` (`WALLET` & `TRANSFER`), and `intelligence-worker`.
   - `notification` & `webhook`: Consume `wallet.payment.refunded.v1`, `wallet.budget.threshold_reached.v1`, and `wallet.savings_goal.completed.v1`.
   - `gateway`: Exposes Milestone 9 authenticated proxy routes.
3. **Run Initial Historical Backfill & Verification**:
   - Preview impact first: `POST /v1/admin/analytics/backfill {"source_stream":"all","batch_size":500,"dry_run":true}`.
   - Execute resumable backfill: `POST /v1/admin/analytics/backfill {"source_stream":"all","batch_size":500,"dry_run":false}`.
   - Validate parity: `POST /v1/admin/analytics/reconcile` (`status = "MATCHED"`, `exceptions_count = 0`).

## 2. Rollback Procedures
- **Safe Application Rollback**: Roll back `gateway`, `notification`, `webhook`, and `wallet` images to Milestone 8. Migration `000020` does not alter M1–M8 columns or triggers, so Milestone 8 binaries operate cleanly on schema version `20`.
- **Schema Rollback (Clean Pre-Traffic Reset Only)**:
  If zero live `savings_goal_contributions` with `ledger_transaction_id` or user budgets/rules need retention:
  `migrate -path db/wallet/migrations -database "$WALLET_MIGRATION_DATABASE_URL" down 1`.
