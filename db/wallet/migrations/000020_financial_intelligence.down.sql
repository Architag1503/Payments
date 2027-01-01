BEGIN;

DROP TABLE IF EXISTS analytics_reconciliation_exceptions;
DROP TABLE IF EXISTS analytics_reconciliation_runs;
DROP TABLE IF EXISTS analytics_backfill_jobs;
DROP TABLE IF EXISTS savings_goal_contributions;
DROP TABLE IF EXISTS savings_goals;
DROP TABLE IF EXISTS budget_alert_history;
DROP TABLE IF EXISTS budget_periods;
DROP TABLE IF EXISTS budget_profiles;
DROP TABLE IF EXISTS analytics_fx_rates;
DROP TABLE IF EXISTS analytics_category_spending;
DROP TABLE IF EXISTS analytics_monthly_metrics;
DROP TABLE IF EXISTS analytics_daily_metrics;
DROP TABLE IF EXISTS analytics_transaction_facts;
DROP TABLE IF EXISTS analytics_processing_checkpoints;
DROP TABLE IF EXISTS analytics_processed_events;
DROP TABLE IF EXISTS transaction_categories;
DROP TABLE IF EXISTS categorization_rules;
DROP TABLE IF EXISTS verified_merchant_classifications;
DROP TABLE IF EXISTS financial_categories;
DROP TABLE IF EXISTS tenant_analytics_preferences;

COMMIT;
