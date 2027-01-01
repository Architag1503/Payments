-- Milestone 9: Financial Intelligence, Categorization, Budgets & Savings Goals queries.

-- 1. Tenant Analytics Preferences
-- name: UpsertTenantAnalyticsPreference :one
INSERT INTO tenant_analytics_preferences (
    tenant_id, reporting_timezone, default_reporting_currency,
    fiscal_year_start_month, refund_budget_offset_enabled,
    ai_categorization_enabled, budget_alert_channels, updated_at
)
VALUES (
    @tenant_id, @reporting_timezone, sqlc.narg(default_reporting_currency),
    @fiscal_year_start_month, @refund_budget_offset_enabled,
    @ai_categorization_enabled, @budget_alert_channels, now()
)
ON CONFLICT (tenant_id) DO UPDATE SET
    reporting_timezone           = EXCLUDED.reporting_timezone,
    default_reporting_currency   = EXCLUDED.default_reporting_currency,
    fiscal_year_start_month      = EXCLUDED.fiscal_year_start_month,
    refund_budget_offset_enabled = EXCLUDED.refund_budget_offset_enabled,
    ai_categorization_enabled    = EXCLUDED.ai_categorization_enabled,
    budget_alert_channels        = EXCLUDED.budget_alert_channels,
    updated_at                   = now()
RETURNING *;

-- name: GetTenantAnalyticsPreference :one
SELECT * FROM tenant_analytics_preferences
WHERE tenant_id = $1;

-- 2. Financial Categories & Verified Merchant Classifications
-- name: ListCategoriesForTenant :many
SELECT * FROM financial_categories
WHERE (tenant_id IS NULL OR tenant_id = @tenant_id)
  AND (@include_inactive::boolean = true OR is_active = true)
ORDER BY is_system DESC, category_type ASC, name ASC;

-- name: GetCategoryByID :one
SELECT * FROM financial_categories
WHERE id = $1
  AND (tenant_id IS NULL OR tenant_id = @tenant_id);

-- name: GetCategoryBySystemSlug :one
SELECT * FROM financial_categories
WHERE tenant_id IS NULL AND slug = $1;

-- name: CreateCustomCategory :one
INSERT INTO financial_categories (
    tenant_id, slug, name, description, parent_category_id, category_type, icon, is_system, is_active
)
VALUES (
    @tenant_id, @slug, @name, @description, sqlc.narg(parent_category_id), @category_type, @icon, false, true
)
RETURNING *;

-- name: UpdateCustomCategory :one
UPDATE financial_categories
SET name = COALESCE(NULLIF(@name::text, ''), name),
    description = COALESCE(@description, description),
    icon = COALESCE(NULLIF(@icon::text, ''), icon),
    updated_at = now()
WHERE id = @id AND tenant_id = @tenant_id AND is_system = false
RETURNING *;

-- name: ArchiveCustomCategory :one
UPDATE financial_categories
SET is_active = false,
    archived_at = now(),
    updated_at = now()
WHERE id = @id AND tenant_id = @tenant_id AND is_system = false
RETURNING *;

-- name: CountCategoryDependencies :one
SELECT (
    (SELECT count(*) FROM transaction_categories tc WHERE tc.tenant_id = @tenant_id AND tc.category_id = @category_id) +
    (SELECT count(*) FROM budget_profiles bp WHERE bp.tenant_id = @tenant_id AND bp.category_id = @category_id)
)::bigint AS refs;

-- name: UpsertVerifiedMerchantClassification :one
INSERT INTO verified_merchant_classifications (
    merchant_id, mcc, merchant_display_name, category_id, verified_source, confidence_bps, updated_at
)
VALUES (
    @merchant_id, @mcc, @merchant_display_name, @category_id, @verified_source, @confidence_bps, now()
)
ON CONFLICT (merchant_id) DO UPDATE SET
    mcc = EXCLUDED.mcc,
    merchant_display_name = EXCLUDED.merchant_display_name,
    category_id = EXCLUDED.category_id,
    verified_source = EXCLUDED.verified_source,
    confidence_bps = EXCLUDED.confidence_bps,
    updated_at = now()
RETURNING *;

-- name: GetVerifiedMerchantClassification :one
SELECT * FROM verified_merchant_classifications
WHERE merchant_id = $1;

-- 3. Categorization Rules & Transaction Category Assignments
-- name: ListCategorizationRulesForTenant :many
SELECT * FROM categorization_rules
WHERE (tenant_id IS NULL OR tenant_id = @tenant_id)
  AND (@include_inactive::boolean = true OR is_active = true)
ORDER BY (tenant_id IS NULL) ASC, priority ASC, created_at ASC;

-- name: GetCategorizationRule :one
SELECT * FROM categorization_rules
WHERE id = $1 AND (tenant_id IS NULL OR tenant_id = @tenant_id);

-- name: CreateCategorizationRule :one
INSERT INTO categorization_rules (
    tenant_id, name, category_id, priority,
    match_merchant_id, match_mcc, match_source_type, match_payment_method,
    match_description_contains, match_metadata_key, match_metadata_value,
    confidence_bps, is_active, created_by
)
VALUES (
    @tenant_id, @name, @category_id, @priority,
    sqlc.narg(match_merchant_id), @match_mcc, @match_source_type, @match_payment_method,
    @match_description_contains, @match_metadata_key, @match_metadata_value,
    @confidence_bps, true, @created_by
)
RETURNING *;

-- name: UpdateCategorizationRule :one
UPDATE categorization_rules
SET name = COALESCE(NULLIF(@name::text, ''), name),
    category_id = COALESCE(sqlc.narg(category_id)::uuid, category_id),
    priority = COALESCE(sqlc.narg(priority)::integer, priority),
    is_active = COALESCE(sqlc.narg(is_active)::boolean, is_active),
    updated_at = now()
WHERE id = @id AND tenant_id = @tenant_id
RETURNING *;

-- name: DeactivateCategorizationRule :one
UPDATE categorization_rules
SET is_active = false,
    updated_at = now()
WHERE id = @id AND tenant_id = @tenant_id
RETURNING *;

-- name: GetTransactionCategory :one
SELECT * FROM transaction_categories
WHERE tenant_id = @tenant_id
  AND transaction_ref_type = @transaction_ref_type
  AND transaction_ref_id = @transaction_ref_id;

-- name: FindTransactionCategoryByRefID :one
SELECT * FROM transaction_categories
WHERE tenant_id = @tenant_id
  AND transaction_ref_id = @transaction_ref_id
ORDER BY user_overridden DESC, assigned_at DESC
LIMIT 1;

-- name: UpsertTransactionCategoryAuto :one
INSERT INTO transaction_categories (
    tenant_id, transaction_ref_type, transaction_ref_id,
    category_id, source, rule_id, confidence_bps, explanation, user_overridden
)
VALUES (
    @tenant_id, @transaction_ref_type, @transaction_ref_id,
    @category_id, @source, sqlc.narg(rule_id), @confidence_bps, @explanation, false
)
ON CONFLICT (tenant_id, transaction_ref_type, transaction_ref_id) DO UPDATE SET
    category_id    = EXCLUDED.category_id,
    source         = EXCLUDED.source,
    rule_id        = EXCLUDED.rule_id,
    confidence_bps = EXCLUDED.confidence_bps,
    explanation    = EXCLUDED.explanation,
    updated_at     = now()
WHERE transaction_categories.user_overridden = false
RETURNING *;

-- name: SetTransactionCategoryOverride :one
INSERT INTO transaction_categories (
    tenant_id, transaction_ref_type, transaction_ref_id,
    category_id, source, rule_id, confidence_bps, explanation,
    user_overridden, overridden_by, overridden_at
)
VALUES (
    @tenant_id, @transaction_ref_type, @transaction_ref_id,
    @category_id, 'user_override', NULL, 10000, @explanation,
    true, @overridden_by, now()
)
ON CONFLICT (tenant_id, transaction_ref_type, transaction_ref_id) DO UPDATE SET
    category_id     = EXCLUDED.category_id,
    source          = 'user_override',
    rule_id         = NULL,
    confidence_bps  = 10000,
    explanation     = EXCLUDED.explanation,
    user_overridden = true,
    overridden_by   = EXCLUDED.overridden_by,
    overridden_at   = now(),
    updated_at      = now()
RETURNING *;

-- 4. Event Deduplication & Consumer Checkpoints
-- name: TryInsertProcessedEvent :execrows
INSERT INTO analytics_processed_events (
    source_stream, event_id, event_type, aggregate_id, stream_seq, status, error_message
)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (source_stream, event_id) DO NOTHING;

-- name: MarkProcessedEventStatus :exec
UPDATE analytics_processed_events
SET status = @status, error_message = @error_message, processed_at = now()
WHERE source_stream = @source_stream AND event_id = @event_id;

-- name: ListDeadLetterAnalyticsEvents :many
SELECT * FROM analytics_processed_events
WHERE status = 'dead_letter'
ORDER BY processed_at DESC
LIMIT @page_size;

-- name: UpsertAnalyticsCheckpoint :exec
INSERT INTO analytics_processing_checkpoints (
    consumer_name, source_stream, last_seq, last_event_id, last_occurred_at, cursor_metadata, updated_at
)
VALUES (
    @consumer_name, @source_stream, @last_seq, sqlc.narg(last_event_id), sqlc.narg(last_occurred_at), @cursor_metadata, now()
)
ON CONFLICT (consumer_name) DO UPDATE SET
    source_stream    = EXCLUDED.source_stream,
    last_seq         = GREATEST(analytics_processing_checkpoints.last_seq, EXCLUDED.last_seq),
    last_event_id    = COALESCE(EXCLUDED.last_event_id, analytics_processing_checkpoints.last_event_id),
    last_occurred_at = COALESCE(EXCLUDED.last_occurred_at, analytics_processing_checkpoints.last_occurred_at),
    cursor_metadata  = EXCLUDED.cursor_metadata,
    updated_at       = now();

-- name: GetAnalyticsCheckpoint :one
SELECT * FROM analytics_processing_checkpoints
WHERE consumer_name = $1;

-- 5. Analytics Transaction Facts & Rollup Delta Projections
-- name: InsertAnalyticsFactIfAbsent :many
INSERT INTO analytics_transaction_facts (
    fact_key, tenant_id, actor_role, account_id, counterparty_id,
    source_type, source_id, ledger_transaction_id, status, direction,
    metric_bucket, amount_minor, fee_minor, currency, payment_method,
    provider, mcc, description, category_id, is_self_transfer,
    exclude_from_budget, occurred_at, fx_quote_id, fx_rate_scaled,
    fx_rate_currency, fx_rate_source, fx_rate_at, source_event_id, metadata
)
VALUES (
    @fact_key, @tenant_id, @actor_role, sqlc.narg(account_id), sqlc.narg(counterparty_id),
    @source_type, @source_id, sqlc.narg(ledger_transaction_id), @status, @direction,
    @metric_bucket, @amount_minor, @fee_minor, @currency, @payment_method,
    @provider, @mcc, @description, sqlc.narg(category_id), @is_self_transfer,
    @exclude_from_budget, @occurred_at, sqlc.narg(fx_quote_id), sqlc.narg(fx_rate_scaled),
    @fx_rate_currency, @fx_rate_source, sqlc.narg(fx_rate_at), sqlc.narg(source_event_id), @metadata
)
ON CONFLICT (fact_key) DO NOTHING
RETURNING *;

-- name: UpdateAnalyticsFactCategory :exec
UPDATE analytics_transaction_facts
SET category_id = @category_id, updated_at = now()
WHERE tenant_id = @tenant_id
  AND source_type = @source_type
  AND source_id = @source_id;

-- name: GetAnalyticsFactByKey :one
SELECT * FROM analytics_transaction_facts
WHERE fact_key = $1;

-- name: QueryMonthlyMetricsRange :many
SELECT * FROM analytics_monthly_metrics
WHERE tenant_id = @tenant_id
  AND (@actor_role::text = '' OR actor_role = @actor_role::text)
  AND (@currency::text = '' OR currency = @currency::text)
  AND metric_month >= @from_month
  AND metric_month <= @to_month
ORDER BY currency ASC, metric_month ASC;

-- name: QueryAnalyticsFactsTimeSeries :many
SELECT
    currency,
    actor_role,
    (date_trunc(@trunc_unit::text, occurred_at AT TIME ZONE @tz::text) AT TIME ZONE @tz::text)::timestamptz AS bucket_start,
    coalesce(sum(CASE WHEN status = 'completed' AND (
        metric_bucket IN ('incoming_funds', 'dispute_recovery')
        OR (metric_bucket = 'completed_payment' AND direction = 'inflow')
        OR (metric_bucket = 'refund' AND direction = 'inflow')
        OR (metric_bucket = 'wallet_transfer_in' AND is_self_transfer = false)
    ) THEN amount_minor ELSE 0 END), 0)::bigint AS incoming_funds_minor,
    coalesce(sum(CASE WHEN status = 'completed' AND (
        (metric_bucket = 'outgoing_funds' AND is_self_transfer = false)
        OR (metric_bucket = 'completed_payment' AND direction = 'outflow' AND is_self_transfer = false)
        OR (metric_bucket = 'refund' AND direction = 'outflow')
        OR (metric_bucket = 'fee')
        OR (metric_bucket = 'wallet_transfer_out' AND is_self_transfer = false)
        OR metric_bucket IN ('payout', 'dispute_debit')
    ) THEN amount_minor ELSE 0 END), 0)::bigint AS outgoing_funds_minor,
    coalesce(sum(CASE WHEN status = 'completed' AND metric_bucket = 'completed_payment' THEN amount_minor ELSE 0 END), 0)::bigint AS completed_payments_minor,
    coalesce(sum(CASE WHEN status = 'completed' AND metric_bucket = 'refund' THEN amount_minor ELSE 0 END), 0)::bigint AS refunds_minor,
    (coalesce(sum(CASE WHEN status = 'completed' THEN fee_minor ELSE 0 END), 0) +
        coalesce(sum(CASE WHEN status = 'completed' AND metric_bucket = 'fee' THEN amount_minor ELSE 0 END), 0))::bigint AS fees_minor,
    count(*) FILTER (WHERE status = 'completed')::bigint AS completed_count,
    count(*) FILTER (WHERE status = 'failed')::bigint AS failed_count,
    count(*) FILTER (WHERE status IN ('initiated', 'pending', 'authorized'))::bigint AS pending_count,
    count(*) FILTER (WHERE metric_bucket = 'refund' AND status = 'completed')::bigint AS refund_count
FROM analytics_transaction_facts
WHERE tenant_id = @tenant_id
  AND (@actor_role::text = '' OR actor_role = @actor_role::text)
  AND (@currency::text = '' OR currency = @currency::text)
  AND occurred_at >= @from_at
  AND occurred_at < @to_at
GROUP BY currency, actor_role, (date_trunc(@trunc_unit::text, occurred_at AT TIME ZONE @tz::text) AT TIME ZONE @tz::text)::timestamptz
ORDER BY currency ASC, bucket_start ASC
LIMIT @page_size OFFSET @page_offset;

-- name: UpsertDailyMetricDelta :exec
INSERT INTO analytics_daily_metrics (
    metric_date, tenant_id, actor_role, currency,
    incoming_funds_minor, outgoing_funds_minor, completed_payments_minor,
    refunds_minor, fees_minor, wallet_transfers_in_minor, wallet_transfers_out_minor,
    escrow_held_minor, escrow_released_minor, payouts_minor,
    dispute_debits_minor, dispute_recoveries_minor,
    completed_count, failed_count, pending_count, refund_count, dispute_count,
    max_tx_minor, min_tx_minor, updated_at
)
VALUES (
    @metric_date, @tenant_id, @actor_role, @currency,
    @incoming_funds_minor, @outgoing_funds_minor, @completed_payments_minor,
    @refunds_minor, @fees_minor, @wallet_transfers_in_minor, @wallet_transfers_out_minor,
    @escrow_held_minor, @escrow_released_minor, @payouts_minor,
    @dispute_debits_minor, @dispute_recoveries_minor,
    @completed_count, @failed_count, @pending_count, @refund_count, @dispute_count,
    @sample_amount_minor, @sample_amount_minor, now()
)
ON CONFLICT (metric_date, tenant_id, actor_role, currency) DO UPDATE SET
    incoming_funds_minor       = analytics_daily_metrics.incoming_funds_minor + EXCLUDED.incoming_funds_minor,
    outgoing_funds_minor       = analytics_daily_metrics.outgoing_funds_minor + EXCLUDED.outgoing_funds_minor,
    completed_payments_minor   = analytics_daily_metrics.completed_payments_minor + EXCLUDED.completed_payments_minor,
    refunds_minor              = analytics_daily_metrics.refunds_minor + EXCLUDED.refunds_minor,
    fees_minor                 = analytics_daily_metrics.fees_minor + EXCLUDED.fees_minor,
    wallet_transfers_in_minor  = analytics_daily_metrics.wallet_transfers_in_minor + EXCLUDED.wallet_transfers_in_minor,
    wallet_transfers_out_minor = analytics_daily_metrics.wallet_transfers_out_minor + EXCLUDED.wallet_transfers_out_minor,
    escrow_held_minor          = analytics_daily_metrics.escrow_held_minor + EXCLUDED.escrow_held_minor,
    escrow_released_minor      = analytics_daily_metrics.escrow_released_minor + EXCLUDED.escrow_released_minor,
    payouts_minor              = analytics_daily_metrics.payouts_minor + EXCLUDED.payouts_minor,
    dispute_debits_minor       = analytics_daily_metrics.dispute_debits_minor + EXCLUDED.dispute_debits_minor,
    dispute_recoveries_minor   = analytics_daily_metrics.dispute_recoveries_minor + EXCLUDED.dispute_recoveries_minor,
    completed_count            = analytics_daily_metrics.completed_count + EXCLUDED.completed_count,
    failed_count               = analytics_daily_metrics.failed_count + EXCLUDED.failed_count,
    pending_count              = analytics_daily_metrics.pending_count + EXCLUDED.pending_count,
    refund_count               = analytics_daily_metrics.refund_count + EXCLUDED.refund_count,
    dispute_count              = analytics_daily_metrics.dispute_count + EXCLUDED.dispute_count,
    max_tx_minor               = GREATEST(analytics_daily_metrics.max_tx_minor, EXCLUDED.max_tx_minor),
    min_tx_minor               = CASE
        WHEN analytics_daily_metrics.min_tx_minor = 0 THEN EXCLUDED.min_tx_minor
        WHEN EXCLUDED.min_tx_minor = 0 THEN analytics_daily_metrics.min_tx_minor
        ELSE LEAST(analytics_daily_metrics.min_tx_minor, EXCLUDED.min_tx_minor)
    END,
    updated_at                 = now();

-- name: UpsertMonthlyMetricDelta :exec
INSERT INTO analytics_monthly_metrics (
    metric_month, tenant_id, actor_role, currency,
    incoming_funds_minor, outgoing_funds_minor, completed_payments_minor,
    refunds_minor, fees_minor, wallet_transfers_in_minor, wallet_transfers_out_minor,
    escrow_held_minor, escrow_released_minor, payouts_minor,
    dispute_debits_minor, dispute_recoveries_minor,
    completed_count, failed_count, pending_count, refund_count, dispute_count,
    max_tx_minor, min_tx_minor, updated_at
)
VALUES (
    @metric_month, @tenant_id, @actor_role, @currency,
    @incoming_funds_minor, @outgoing_funds_minor, @completed_payments_minor,
    @refunds_minor, @fees_minor, @wallet_transfers_in_minor, @wallet_transfers_out_minor,
    @escrow_held_minor, @escrow_released_minor, @payouts_minor,
    @dispute_debits_minor, @dispute_recoveries_minor,
    @completed_count, @failed_count, @pending_count, @refund_count, @dispute_count,
    @sample_amount_minor, @sample_amount_minor, now()
)
ON CONFLICT (metric_month, tenant_id, actor_role, currency) DO UPDATE SET
    incoming_funds_minor       = analytics_monthly_metrics.incoming_funds_minor + EXCLUDED.incoming_funds_minor,
    outgoing_funds_minor       = analytics_monthly_metrics.outgoing_funds_minor + EXCLUDED.outgoing_funds_minor,
    completed_payments_minor   = analytics_monthly_metrics.completed_payments_minor + EXCLUDED.completed_payments_minor,
    refunds_minor              = analytics_monthly_metrics.refunds_minor + EXCLUDED.refunds_minor,
    fees_minor                 = analytics_monthly_metrics.fees_minor + EXCLUDED.fees_minor,
    wallet_transfers_in_minor  = analytics_monthly_metrics.wallet_transfers_in_minor + EXCLUDED.wallet_transfers_in_minor,
    wallet_transfers_out_minor = analytics_monthly_metrics.wallet_transfers_out_minor + EXCLUDED.wallet_transfers_out_minor,
    escrow_held_minor          = analytics_monthly_metrics.escrow_held_minor + EXCLUDED.escrow_held_minor,
    escrow_released_minor      = analytics_monthly_metrics.escrow_released_minor + EXCLUDED.escrow_released_minor,
    payouts_minor              = analytics_monthly_metrics.payouts_minor + EXCLUDED.payouts_minor,
    dispute_debits_minor       = analytics_monthly_metrics.dispute_debits_minor + EXCLUDED.dispute_debits_minor,
    dispute_recoveries_minor   = analytics_monthly_metrics.dispute_recoveries_minor + EXCLUDED.dispute_recoveries_minor,
    completed_count            = analytics_monthly_metrics.completed_count + EXCLUDED.completed_count,
    failed_count               = analytics_monthly_metrics.failed_count + EXCLUDED.failed_count,
    pending_count              = analytics_monthly_metrics.pending_count + EXCLUDED.pending_count,
    refund_count               = analytics_monthly_metrics.refund_count + EXCLUDED.refund_count,
    dispute_count              = analytics_monthly_metrics.dispute_count + EXCLUDED.dispute_count,
    max_tx_minor               = GREATEST(analytics_monthly_metrics.max_tx_minor, EXCLUDED.max_tx_minor),
    min_tx_minor               = CASE
        WHEN analytics_monthly_metrics.min_tx_minor = 0 THEN EXCLUDED.min_tx_minor
        WHEN EXCLUDED.min_tx_minor = 0 THEN analytics_monthly_metrics.min_tx_minor
        ELSE LEAST(analytics_monthly_metrics.min_tx_minor, EXCLUDED.min_tx_minor)
    END,
    updated_at                 = now();

-- name: UpsertCategorySpendingDelta :exec
INSERT INTO analytics_category_spending (
    metric_date, tenant_id, actor_role, category_id, currency,
    gross_spending_minor, refund_offset_minor, tx_count, updated_at
)
VALUES (
    @metric_date, @tenant_id, @actor_role, @category_id, @currency,
    @gross_spending_minor, @refund_offset_minor, @tx_count, now()
)
ON CONFLICT (metric_date, tenant_id, actor_role, category_id, currency) DO UPDATE SET
    gross_spending_minor = analytics_category_spending.gross_spending_minor + EXCLUDED.gross_spending_minor,
    refund_offset_minor  = analytics_category_spending.refund_offset_minor + EXCLUDED.refund_offset_minor,
    tx_count             = analytics_category_spending.tx_count + EXCLUDED.tx_count,
    updated_at           = now();

-- 6. Read-Only Analytics Queries (Executed on Reports Pool / Read Models)
-- name: QueryDailyMetricsRange :many
SELECT * FROM analytics_daily_metrics
WHERE tenant_id = @tenant_id
  AND (@actor_role::text = '' OR actor_role = @actor_role::text)
  AND (@currency::text = '' OR currency = @currency::text)
  AND metric_date >= @from_date
  AND metric_date <= @to_date
ORDER BY currency ASC, metric_date ASC;

-- name: QueryAnalyticsFactsSummaryByCurrency :many
SELECT
    currency,
    actor_role,
    coalesce(sum(CASE WHEN status = 'completed' AND (
        metric_bucket IN ('incoming_funds', 'dispute_recovery')
        OR (metric_bucket = 'completed_payment' AND direction = 'inflow')
        OR (metric_bucket = 'refund' AND direction = 'inflow')
        OR (metric_bucket = 'wallet_transfer_in' AND is_self_transfer = false)
    ) THEN amount_minor ELSE 0 END), 0)::bigint AS incoming_funds_minor,
    coalesce(sum(CASE WHEN status = 'completed' AND (
        (metric_bucket = 'outgoing_funds' AND is_self_transfer = false)
        OR (metric_bucket = 'completed_payment' AND direction = 'outflow' AND is_self_transfer = false)
        OR (metric_bucket = 'refund' AND direction = 'outflow')
        OR (metric_bucket = 'fee')
        OR (metric_bucket = 'wallet_transfer_out' AND is_self_transfer = false)
        OR metric_bucket IN ('payout', 'dispute_debit')
    ) THEN amount_minor ELSE 0 END), 0)::bigint AS outgoing_funds_minor,
    coalesce(sum(CASE WHEN status = 'completed' AND metric_bucket = 'completed_payment' THEN amount_minor ELSE 0 END), 0)::bigint AS completed_payments_minor,
    coalesce(sum(CASE WHEN status = 'completed' AND metric_bucket = 'refund' THEN amount_minor ELSE 0 END), 0)::bigint AS refunds_minor,
    (coalesce(sum(CASE WHEN status = 'completed' THEN fee_minor ELSE 0 END), 0) +
        coalesce(sum(CASE WHEN status = 'completed' AND metric_bucket = 'fee' THEN amount_minor ELSE 0 END), 0))::bigint AS fees_minor,
    coalesce(sum(CASE WHEN status = 'completed' AND metric_bucket = 'wallet_transfer_in' THEN amount_minor ELSE 0 END), 0)::bigint AS wallet_transfers_in_minor,
    coalesce(sum(CASE WHEN status = 'completed' AND metric_bucket = 'wallet_transfer_out' THEN amount_minor ELSE 0 END), 0)::bigint AS wallet_transfers_out_minor,
    coalesce(sum(CASE WHEN metric_bucket = 'escrow_hold' THEN amount_minor ELSE 0 END), 0)::bigint AS escrow_held_minor,
    coalesce(sum(CASE WHEN metric_bucket = 'escrow_release' THEN amount_minor ELSE 0 END), 0)::bigint AS escrow_released_minor,
    coalesce(sum(CASE WHEN status = 'completed' AND metric_bucket = 'payout' THEN amount_minor ELSE 0 END), 0)::bigint AS payouts_minor,
    coalesce(sum(CASE WHEN status = 'completed' AND metric_bucket = 'dispute_debit' THEN amount_minor ELSE 0 END), 0)::bigint AS dispute_debits_minor,
    coalesce(sum(CASE WHEN status = 'completed' AND metric_bucket = 'dispute_recovery' THEN amount_minor ELSE 0 END), 0)::bigint AS dispute_recoveries_minor,
    count(*) FILTER (WHERE status = 'completed')::bigint AS completed_count,
    count(*) FILTER (WHERE status = 'failed')::bigint AS failed_count,
    count(*) FILTER (WHERE status IN ('initiated', 'pending', 'authorized'))::bigint AS pending_count,
    count(*) FILTER (WHERE metric_bucket = 'refund' AND status = 'completed')::bigint AS refund_count,
    count(*) FILTER (WHERE source_type IN ('dispute', 'dispute_adjustment'))::bigint AS dispute_count,
    coalesce(max(CASE WHEN status = 'completed' THEN amount_minor END), 0)::bigint AS max_tx_minor,
    coalesce(min(CASE WHEN status = 'completed' THEN amount_minor END), 0)::bigint AS min_tx_minor
FROM analytics_transaction_facts
WHERE tenant_id = @tenant_id
  AND (@actor_role::text = '' OR actor_role = @actor_role::text)
  AND (@currency::text = '' OR currency = @currency::text)
  AND occurred_at >= @from_at
  AND occurred_at < @to_at
GROUP BY currency, actor_role
ORDER BY currency ASC, actor_role ASC;

-- name: QueryAnalyticsFactsCategoryBreakdown :many
SELECT
    f.currency,
    f.actor_role,
    coalesce(f.category_id, '00000000-0000-7000-9000-000000000019'::uuid) AS category_id,
    c.slug AS category_slug,
    c.name AS category_name,
    c.category_type,
    coalesce(sum(CASE WHEN f.status = 'completed' AND f.direction = 'outflow' AND f.is_self_transfer = false THEN f.amount_minor ELSE 0 END), 0)::bigint AS spending_minor,
    coalesce(sum(CASE WHEN f.status = 'completed' AND f.direction = 'inflow' THEN f.amount_minor ELSE 0 END), 0)::bigint AS inflow_minor,
    coalesce(sum(CASE WHEN f.status = 'completed' AND f.metric_bucket = 'refund' THEN f.amount_minor ELSE 0 END), 0)::bigint AS refund_minor,
    count(*) FILTER (WHERE f.status = 'completed')::bigint AS tx_count
FROM analytics_transaction_facts f
JOIN financial_categories c ON c.id = coalesce(f.category_id, '00000000-0000-7000-9000-000000000019'::uuid)
WHERE f.tenant_id = @tenant_id
  AND (@actor_role::text = '' OR f.actor_role = @actor_role::text)
  AND (@currency::text = '' OR f.currency = @currency::text)
  AND f.occurred_at >= @from_at
  AND f.occurred_at < @to_at
GROUP BY f.currency, f.actor_role, coalesce(f.category_id, '00000000-0000-7000-9000-000000000019'::uuid), c.slug, c.name, c.category_type
ORDER BY f.currency ASC, spending_minor DESC, inflow_minor DESC;

-- name: ListAnalyticsFactsPaginated :many
SELECT * FROM analytics_transaction_facts
WHERE tenant_id = @tenant_id
  AND (@actor_role::text = '' OR actor_role = @actor_role::text)
  AND (@currency::text = '' OR currency = @currency::text)
  AND (@status::text = '' OR status = @status::text)
  AND (sqlc.narg(category_id)::uuid IS NULL OR category_id = sqlc.narg(category_id)::uuid)
  AND occurred_at >= @from_at
  AND occurred_at < @to_at
ORDER BY occurred_at DESC, id DESC
LIMIT @page_size OFFSET @page_offset;

-- name: SumEligibleBudgetSpending :one
SELECT
    coalesce(sum(CASE WHEN status = 'completed' AND direction = 'outflow' AND is_self_transfer = false AND exclude_from_budget = false THEN amount_minor ELSE 0 END), 0)::bigint AS spent_minor,
    coalesce(sum(CASE WHEN status = 'completed' AND metric_bucket = 'refund' AND exclude_from_budget = false THEN amount_minor ELSE 0 END), 0)::bigint AS refunded_minor
FROM analytics_transaction_facts
WHERE tenant_id = @tenant_id
  AND currency = @currency
  AND occurred_at >= @from_at
  AND occurred_at < @to_at
  AND (sqlc.narg(category_id)::uuid IS NULL OR category_id = sqlc.narg(category_id)::uuid)
  AND (sqlc.narg(target_merchant_id)::uuid IS NULL OR counterparty_id = sqlc.narg(target_merchant_id)::uuid);

-- 7. Historical FX Rates Snapshot
-- name: UpsertAnalyticsFXRate :exec
INSERT INTO analytics_fx_rates (base_currency, quote_currency, rate_scaled, rate_source, captured_at)
VALUES (@base_currency, @quote_currency, @rate_scaled, @rate_source, @captured_at)
ON CONFLICT (base_currency, quote_currency, captured_at) DO UPDATE SET
    rate_scaled = EXCLUDED.rate_scaled,
    rate_source = EXCLUDED.rate_source;

-- name: LookupAnalyticsFXRateAt :one
SELECT * FROM analytics_fx_rates
WHERE base_currency = @base_currency
  AND quote_currency = @quote_currency
  AND captured_at <= @as_of
ORDER BY captured_at DESC
LIMIT 1;

-- 8. Budgets, Periods & Alert History
-- name: CreateBudgetProfile :one
INSERT INTO budget_profiles (
    tenant_id, owner_user_id, name, category_id, target_merchant_id,
    currency, limit_amount_minor, period_type, custom_start_at, custom_end_at,
    timezone, alert_thresholds_pct, include_refunds_offset, status, idempotency_key
)
VALUES (
    @tenant_id, @owner_user_id, @name, sqlc.narg(category_id), sqlc.narg(target_merchant_id),
    @currency, @limit_amount_minor, @period_type, sqlc.narg(custom_start_at), sqlc.narg(custom_end_at),
    @timezone, @alert_thresholds_pct, @include_refunds_offset, 'ACTIVE', @idempotency_key
)
RETURNING *;

-- name: GetBudgetProfile :one
SELECT * FROM budget_profiles
WHERE id = @id AND tenant_id = @tenant_id;

-- name: LockBudgetProfile :one
SELECT * FROM budget_profiles
WHERE id = @id AND tenant_id = @tenant_id
FOR UPDATE;

-- name: ListBudgetProfiles :many
SELECT * FROM budget_profiles
WHERE tenant_id = @tenant_id
  AND (@status::text = '' OR status = @status::text)
  AND (@currency::text = '' OR currency = @currency::text)
ORDER BY created_at DESC, id DESC
LIMIT @page_size OFFSET @page_offset;

-- name: UpdateBudgetProfile :one
UPDATE budget_profiles
SET name = COALESCE(NULLIF(@name::text, ''), name),
    limit_amount_minor = COALESCE(sqlc.narg(limit_amount_minor)::bigint, limit_amount_minor),
    alert_thresholds_pct = COALESCE(sqlc.narg(alert_thresholds_pct)::integer[], alert_thresholds_pct),
    include_refunds_offset = COALESCE(sqlc.narg(include_refunds_offset)::boolean, include_refunds_offset),
    timezone = COALESCE(NULLIF(@timezone::text, ''), timezone),
    version = version + 1,
    updated_at = now()
WHERE id = @id AND tenant_id = @tenant_id AND status <> 'ARCHIVED'
RETURNING *;

-- name: SetBudgetProfileStatus :one
UPDATE budget_profiles
SET status = @status,
    version = version + 1,
    updated_at = now()
WHERE id = @id AND tenant_id = @tenant_id
RETURNING *;

-- name: ListActiveBudgetsByTenantCurrency :many
SELECT * FROM budget_profiles
WHERE tenant_id = @tenant_id
  AND status = 'ACTIVE'
  AND currency = @currency;

-- name: UpsertBudgetPeriodSnapshot :one
INSERT INTO budget_periods (
    budget_id, tenant_id, profile_version, period_start, period_end,
    limit_amount_minor, currency, category_id, target_merchant_id,
    include_refunds_offset, spent_minor, refunded_minor, net_spent_minor,
    status, last_evaluated_at
)
VALUES (
    @budget_id, @tenant_id, @profile_version, @period_start, @period_end,
    @limit_amount_minor, @currency, sqlc.narg(category_id), sqlc.narg(target_merchant_id),
    @include_refunds_offset, @spent_minor, @refunded_minor, @net_spent_minor,
    @status, now()
)
ON CONFLICT (budget_id, period_start, period_end) DO UPDATE SET
    spent_minor       = EXCLUDED.spent_minor,
    refunded_minor    = EXCLUDED.refunded_minor,
    net_spent_minor   = EXCLUDED.net_spent_minor,
    status            = EXCLUDED.status,
    last_evaluated_at = now(),
    updated_at        = now()
RETURNING *;

-- name: ListBudgetPeriods :many
SELECT * FROM budget_periods
WHERE budget_id = @budget_id AND tenant_id = @tenant_id
ORDER BY period_start DESC
LIMIT @page_size;

-- name: TryInsertBudgetAlert :many
INSERT INTO budget_alert_history (
    budget_id, budget_period_id, tenant_id, threshold_pct,
    utilization_bps, spent_minor, limit_amount_minor, currency,
    outbox_event_id, delivery_status
)
VALUES (
    @budget_id, @budget_period_id, @tenant_id, @threshold_pct,
    @utilization_bps, @spent_minor, @limit_amount_minor, @currency,
    sqlc.narg(outbox_event_id), @delivery_status
)
ON CONFLICT (budget_period_id, threshold_pct) DO NOTHING
RETURNING *;

-- name: ListBudgetAlerts :many
SELECT * FROM budget_alert_history
WHERE budget_id = @budget_id AND tenant_id = @tenant_id
ORDER BY triggered_at DESC
LIMIT @page_size;

-- 9. Savings Goals & Contributions
-- name: CreateSavingsGoal :one
INSERT INTO savings_goals (
    tenant_id, owner_user_id, name, description, target_amount_minor,
    current_amount_minor, currency, target_date, linked_wallet_id,
    funding_mode, status, idempotency_key
)
VALUES (
    @tenant_id, @owner_user_id, @name, @description, @target_amount_minor,
    0, @currency, sqlc.narg(target_date), sqlc.narg(linked_wallet_id),
    @funding_mode, 'ACTIVE', @idempotency_key
)
RETURNING *;

-- name: GetSavingsGoal :one
SELECT * FROM savings_goals
WHERE id = @id AND tenant_id = @tenant_id;

-- name: LockSavingsGoal :one
SELECT * FROM savings_goals
WHERE id = @id AND tenant_id = @tenant_id
FOR UPDATE;

-- name: ListSavingsGoals :many
SELECT * FROM savings_goals
WHERE tenant_id = @tenant_id
  AND (@status::text = '' OR status = @status::text)
ORDER BY created_at DESC, id DESC
LIMIT @page_size OFFSET @page_offset;

-- name: UpdateSavingsGoalFields :one
UPDATE savings_goals
SET name = COALESCE(NULLIF(@name::text, ''), name),
    description = COALESCE(@description, description),
    target_amount_minor = COALESCE(sqlc.narg(target_amount_minor)::bigint, target_amount_minor),
    target_date = COALESCE(sqlc.narg(target_date)::timestamptz, target_date),
    status = @status,
    completed_at = sqlc.narg(completed_at),
    version = version + 1,
    updated_at = now()
WHERE id = @id AND tenant_id = @tenant_id
RETURNING *;

-- name: ApplySavingsGoalProgress :one
UPDATE savings_goals
SET current_amount_minor = current_amount_minor + @delta_minor,
    status = @new_status,
    completed_at = COALESCE(sqlc.narg(completed_at)::timestamptz, completed_at),
    version = version + 1,
    updated_at = now()
WHERE id = @id AND tenant_id = @tenant_id
RETURNING *;

-- name: InsertSavingsGoalContributionIfAbsent :many
INSERT INTO savings_goal_contributions (
    goal_id, tenant_id, actor_id, contribution_mode, amount_minor,
    currency, source_wallet_id, destination_wallet_id,
    ledger_transaction_id, note, idempotency_key
)
VALUES (
    @goal_id, @tenant_id, @actor_id, @contribution_mode, @amount_minor,
    @currency, sqlc.narg(source_wallet_id), sqlc.narg(destination_wallet_id),
    sqlc.narg(ledger_transaction_id), @note, @idempotency_key
)
ON CONFLICT (goal_id, idempotency_key) DO NOTHING
RETURNING *;

-- name: GetSavingsGoalContributionByIdemp :one
SELECT * FROM savings_goal_contributions
WHERE goal_id = @goal_id AND idempotency_key = @idempotency_key;

-- name: ListSavingsGoalContributions :many
SELECT * FROM savings_goal_contributions
WHERE goal_id = @goal_id AND tenant_id = @tenant_id
ORDER BY created_at DESC
LIMIT @page_size OFFSET @page_offset;

-- name: ExpireOverdueSavingsGoals :many
UPDATE savings_goals
SET status = 'EXPIRED',
    version = version + 1,
    updated_at = now()
WHERE status = 'ACTIVE'
  AND target_date IS NOT NULL
  AND target_date < now()
  AND current_amount_minor < target_amount_minor
RETURNING *;

-- 10. Backfill & Reconciliation Queries
-- name: CreateBackfillJob :one
INSERT INTO analytics_backfill_jobs (
    requested_by, tenant_id, source_stream, batch_size, dry_run, status
)
VALUES (
    @requested_by, sqlc.narg(tenant_id), @source_stream, @batch_size, @dry_run, 'PENDING'
)
RETURNING *;

-- name: GetBackfillJob :one
SELECT * FROM analytics_backfill_jobs WHERE id = $1;

-- name: ListBackfillJobs :many
SELECT * FROM analytics_backfill_jobs
ORDER BY created_at DESC
LIMIT @page_size;

-- name: UpdateBackfillJobProgress :one
UPDATE analytics_backfill_jobs
SET status                   = @status,
    cursor_state             = @cursor_state,
    scanned_count            = @scanned_count,
    inserted_facts_count     = @inserted_facts_count,
    skipped_duplicates_count = @skipped_duplicates_count,
    error_message            = @error_message,
    started_at               = COALESCE(started_at, sqlc.narg(started_at)),
    completed_at             = sqlc.narg(completed_at),
    updated_at               = now()
WHERE id = @id
RETURNING *;

-- name: CreateAnalyticsReconRun :one
INSERT INTO analytics_reconciliation_runs (tenant_id, triggered_by, status)
VALUES (sqlc.narg(tenant_id), @triggered_by, 'RUNNING')
RETURNING *;

-- name: CompleteAnalyticsReconRun :one
UPDATE analytics_reconciliation_runs
SET status              = @status,
    checked_payments    = @checked_payments,
    checked_refunds     = @checked_refunds,
    checked_adjustments = @checked_adjustments,
    checked_ledger_days = @checked_ledger_days,
    exceptions_count    = @exceptions_count,
    summary             = @summary,
    completed_at        = now()
WHERE id = @id
RETURNING *;

-- name: ListAnalyticsReconRuns :many
SELECT * FROM analytics_reconciliation_runs
WHERE (sqlc.narg(tenant_id)::uuid IS NULL OR tenant_id = sqlc.narg(tenant_id)::uuid)
ORDER BY started_at DESC
LIMIT @page_size;

-- name: InsertAnalyticsReconException :one
INSERT INTO analytics_reconciliation_exceptions (
    run_id, tenant_id, source_type, source_id, currency,
    mismatch_type, severity, expected_value, actual_value, details
)
VALUES (
    @run_id, sqlc.narg(tenant_id), @source_type, sqlc.narg(source_id), @currency,
    @mismatch_type, @severity, @expected_value, @actual_value, @details
)
RETURNING *;

-- name: ListAnalyticsReconExceptions :many
SELECT * FROM analytics_reconciliation_exceptions
WHERE (@status::text = '' OR status = @status::text)
  AND (sqlc.narg(tenant_id)::uuid IS NULL OR tenant_id = sqlc.narg(tenant_id)::uuid)
ORDER BY created_at DESC
LIMIT @page_size;

-- name: ResolveAnalyticsReconException :one
UPDATE analytics_reconciliation_exceptions
SET status = @status,
    resolution_notes = @resolution_notes,
    resolved_by = @resolved_by,
    resolved_at = now()
WHERE id = @id
RETURNING *;
