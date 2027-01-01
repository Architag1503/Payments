# Analytics Data Model & Migration `000020`

Migration: [000020_financial_intelligence.up.sql](file:///A:/GolangProjects/Payments/payments/db/wallet/migrations/000020_financial_intelligence.up.sql) / [000020_financial_intelligence.down.sql](file:///A:/GolangProjects/Payments/payments/db/wallet/migrations/000020_financial_intelligence.down.sql).

## 1. Tables Owned by Financial Intelligence

| Table | Purpose | Key Constraints / Indexes |
|---|---|---|
| `tenant_analytics_preferences` | IANA timezone, default reporting currency, FY start month, refund/AI/alert flags | `PRIMARY KEY (tenant_id)` |
| `financial_categories` | 19 seeded system defaults + tenant custom soft-archivable categories | Partial unique slugs (`tenant_id IS NULL` vs per-tenant) |
| `verified_merchant_classifications` | Trusted platform MCC & category lookup | `PRIMARY KEY (merchant_id)` |
| `categorization_rules` | Tenant custom & deterministic system classification predicates | `(tenant_id, is_active, priority ASC)` |
| `transaction_categories` | Explainable assignments with sticky `user_overridden` lock | `UNIQUE (tenant_id, transaction_ref_type, transaction_ref_id)` |
| `analytics_processed_events` | Durable JetStream deduplication & dead-letter tracking | `PRIMARY KEY (source_stream, event_id)` |
| `analytics_processing_checkpoints` | Monotonic JetStream sequence & timestamp watermarks | `PRIMARY KEY (consumer_name)` |
| `analytics_transaction_facts` | Multi-perspective normalized financial read model (`merchant`/`customer`/`wallet_owner`) | `UNIQUE (fact_key)`, composite tenant/role/currency/time & category indexes |
| `analytics_daily_metrics` | Pre-aggregated UTC daily volume, min/max & status counts | `PRIMARY KEY (metric_date, tenant_id, actor_role, currency)` |
| `analytics_monthly_metrics` | Pre-aggregated UTC monthly volume & status counts | `PRIMARY KEY (metric_month, tenant_id, actor_role, currency)` |
| `analytics_category_spending` | Daily category gross outflow & refund offset totals | `PRIMARY KEY (metric_date, tenant_id, actor_role, category_id, currency)` |
| `analytics_fx_rates` | Point-in-time FX valuation snapshots (`rate_scaled`, source, captured_at) | `PRIMARY KEY (base_currency, quote_currency, captured_at)` |
| `budget_profiles` | Versioned spending limits (monthly, weekly, custom, category/merchant filters) | `UNIQUE (tenant_id, idempotency_key)` |
| `budget_periods` | Immutable historical window snapshots preserving past limits & net spend | `UNIQUE (budget_id, period_start, period_end)` |
| `budget_alert_history` | Append-only deduplicated threshold alerts linked to outbox events | `UNIQUE (budget_period_id, threshold_pct)`; `REVOKE UPDATE, DELETE` from `wallet_app` |
| `savings_goals` | Active/Completed/Paused/Cancelled/Expired goals (`tracking_only` or `wallet_transfer`) | `UNIQUE (tenant_id, idempotency_key)` |
| `savings_goal_contributions` | Append-only contribution log linking optional real `transactions(id)` | `UNIQUE (goal_id, idempotency_key)`; `CHECK ((mode='wallet_transfer') = (ledger_transaction_id IS NOT NULL))` |
| `analytics_backfill_jobs` | Resumable cursor-tracked bounded-batch historical backfill jobs | Status + timestamp index |
| `analytics_reconciliation_runs` | Audit log of periodic analytics vs ledger reconciliation sweeps | `(started_at DESC)` index |
| `analytics_reconciliation_exceptions` | Explicit discrepancy queue (`missing_fact`, `amount_mismatch`, `metric_drift`, etc.) | `(status, severity, created_at DESC)` index |

## 2. Neon & PostgreSQL 17 Compatibility
- Uses standard PostgreSQL DDL compatible with both local PostgreSQL 17 (`wallet_owner` -> `wallet_app`) and Neon Serverless PostgreSQL 18.7 (`gen_random_uuid()`, generated `occurred_date_utc` column `((occurred_at AT TIME ZONE 'UTC')::date)`).
- Least-privilege `GRANT`/`REVOKE` mirrors Milestones 3–8 (`wallet_app` cannot `UPDATE` or `DELETE` `budget_alert_history` or `savings_goal_contributions`).
