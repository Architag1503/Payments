# Historical Analytics Backfill Engine

Implemented in [backfill.go](file:///A:/GolangProjects/Payments/payments/internal/intelligence/backfill.go).

## 1. Design Goals
- Populate `analytics_transaction_facts`, `transaction_categories`, `analytics_daily_metrics`, `analytics_monthly_metrics`, and `analytics_category_spending` from pre-existing Milestone 1–8 authoritative records without locking live payments or transfers.
- Support resumable execution, bounded batch sizing (`1..2000`, default `200`), dry-run preview mode, and full idempotency alongside real-time NATS event consumers.

## 2. Supported Authoritative Sources
- `payments` (checkout & subscription/recurring payments)
- `payment_refunds` (`SUCCEEDED` payment refunds)
- `transfers_entries` (ledger `deposit` and direct `transfer` transactions from `transactions`/`entries`/`accounts`)
- `escrow` (`escrow_releases`)
- `payouts` (`payout_instructions` reflecting `SUCCEEDED`, `FAILED`, `REVERSED`, and `PENDING`)
- `dispute_adjustments` (`COMPLETED` dispute adjustments: debits, fees, recoveries)
- `all` (iterates sequentially across all 6 streams)

## 3. Resumable Cursor & Concurrency Model
- Reads use keyset pagination `(created_at, id) > (cursor.at, cursor.id)` on the dedicated `reports` connection pool (`WALLET_DB_REPORT_CONNS`), holding **zero locks** on source payment or ledger tables.
- Each bounded batch executes in its own short `READ COMMITTED` transaction calling `projectFactsFromSpecs(..., job.DryRun)` and updates `analytics_backfill_jobs.cursor_state` (`JSONB`).
- If a worker restarts or fails mid-run, `POST /v1/admin/analytics/backfill/{id}/resume` resumes strictly from the last saved `(at, id)` cursor; overlapping records hit `fact_key` conflict protection and increment `skipped_duplicates_count` cleanly.
- Pre-existing manual category overrides (`transaction_categories.user_overridden = true`) are preserved untouched during backfill.
