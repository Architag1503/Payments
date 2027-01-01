BEGIN;

-- Milestone 9: Financial Intelligence, Analytics Read Models, Spending Categorization,
-- Budgets & Savings Goals.
-- Compatible with local Docker PostgreSQL 17 and Neon PostgreSQL 18.7 (`wallet_owner` -> `wallet_app`).

-- 1. Tenant / User Reporting Preferences & IANA Timezone Configuration.
CREATE TABLE tenant_analytics_preferences (
    tenant_id                    uuid        PRIMARY KEY,
    reporting_timezone           text        NOT NULL DEFAULT 'UTC',
    default_reporting_currency   text        CHECK (default_reporting_currency IS NULL OR default_reporting_currency ~ '^[A-Z]{3}$'),
    fiscal_year_start_month      integer     NOT NULL DEFAULT 1 CHECK (fiscal_year_start_month BETWEEN 1 AND 12),
    refund_budget_offset_enabled boolean     NOT NULL DEFAULT true,
    ai_categorization_enabled    boolean     NOT NULL DEFAULT false,
    budget_alert_channels        text[]      NOT NULL DEFAULT ARRAY['email', 'in_app']::text[],
    created_at                   timestamptz NOT NULL DEFAULT now(),
    updated_at                   timestamptz NOT NULL DEFAULT now()
);

-- 2. User-Facing Financial Categories (distinct from double-entry accounting ledger accounts).
CREATE TABLE financial_categories (
    id                 uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id          uuid,
    slug               text        NOT NULL CHECK (slug ~ '^[a-z0-9][a-z0-9_-]{0,63}$'),
    name               text        NOT NULL CHECK (char_length(trim(name)) BETWEEN 1 AND 80),
    description        text        NOT NULL DEFAULT '',
    parent_category_id uuid        REFERENCES financial_categories (id),
    category_type      text        NOT NULL CHECK (category_type IN ('expense', 'income', 'transfer', 'fee', 'refund', 'adjustment', 'other')),
    icon               text        NOT NULL DEFAULT 'tag',
    is_system          boolean     NOT NULL DEFAULT false,
    is_active          boolean     NOT NULL DEFAULT true,
    archived_at        timestamptz,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    CHECK ((is_system AND tenant_id IS NULL) OR (NOT is_system AND tenant_id IS NOT NULL))
);

CREATE UNIQUE INDEX financial_categories_system_slug_uq
    ON financial_categories (slug) WHERE tenant_id IS NULL;
CREATE UNIQUE INDEX financial_categories_tenant_slug_uq
    ON financial_categories (tenant_id, slug) WHERE tenant_id IS NOT NULL;
CREATE INDEX financial_categories_tenant_active_idx
    ON financial_categories (tenant_id, is_active, category_type);

-- Deterministic seed of the 19 default financial categories.
INSERT INTO financial_categories (id, tenant_id, slug, name, description, category_type, icon, is_system, is_active) VALUES
    ('00000000-0000-7000-9000-000000000001', NULL, 'shopping',          'Shopping',          'Retail purchases, ecommerce, consumer goods',                'expense',    'shopping-bag', true, true),
    ('00000000-0000-7000-9000-000000000002', NULL, 'food_and_dining',   'Food and Dining',   'Restaurants, cafes, food delivery',                          'expense',    'utensils',     true, true),
    ('00000000-0000-7000-9000-000000000003', NULL, 'groceries',         'Groceries',         'Supermarkets, fresh produce, household groceries',           'expense',    'shopping-cart',true, true),
    ('00000000-0000-7000-9000-000000000004', NULL, 'transportation',    'Transportation',    'Transit, ride-hailing, fuel, tolls, parking',                'expense',    'car',          true, true),
    ('00000000-0000-7000-9000-000000000005', NULL, 'travel',            'Travel',            'Flights, hotels, rail tickets, travel agencies',             'expense',    'plane',        true, true),
    ('00000000-0000-7000-9000-000000000006', NULL, 'healthcare',        'Healthcare',        'Medical clinics, pharmacies, diagnostics, wellness',         'expense',    'heart-pulse',  true, true),
    ('00000000-0000-7000-9000-000000000007', NULL, 'education',         'Education',         'Tuition, courses, books, training programs',                 'expense',    'book-open',    true, true),
    ('00000000-0000-7000-9000-000000000008', NULL, 'entertainment',     'Entertainment',     'Streaming media, events, gaming, tickets',                   'expense',    'film',         true, true),
    ('00000000-0000-7000-9000-000000000009', NULL, 'utilities',         'Utilities',         'Electricity, water, internet, telecom bills',                'expense',    'zap',          true, true),
    ('00000000-0000-7000-9000-000000000010', NULL, 'housing',           'Housing',           'Rent, mortgage payments, property maintenance',              'expense',    'home',         true, true),
    ('00000000-0000-7000-9000-000000000011', NULL, 'insurance',         'Insurance',         'Health, life, property, vehicle insurance premiums',         'expense',    'shield',       true, true),
    ('00000000-0000-7000-9000-000000000012', NULL, 'subscriptions',     'Subscriptions',     'Recurring SaaS, memberships, subscription plans',            'expense',    'repeat',       true, true),
    ('00000000-0000-7000-9000-000000000013', NULL, 'business_expenses', 'Business Expenses', 'Software, suppliers, vendor invoices, cloud infrastructure', 'expense',    'briefcase',    true, true),
    ('00000000-0000-7000-9000-000000000014', NULL, 'salary_and_income', 'Salary and Income', 'Deposits, salary payouts, merchant revenue inflows',         'income',     'wallet',       true, true),
    ('00000000-0000-7000-9000-000000000015', NULL, 'investments',       'Investments',       'Treasury, FX conversions, investment allocations',           'other',      'trending-up',  true, true),
    ('00000000-0000-7000-9000-000000000016', NULL, 'transfers',         'Transfers',         'Peer-to-peer and wallet-to-wallet transfers',                'transfer',   'arrow-left-right', true, true),
    ('00000000-0000-7000-9000-000000000017', NULL, 'fees_and_charges',  'Fees and Charges',  'FX conversion fees, platform fees, dispute charges',         'fee',        'percent',      true, true),
    ('00000000-0000-7000-9000-000000000018', NULL, 'refunds',           'Refunds',           'Completed payment and escrow refunds',                       'refund',     'rotate-ccw',   true, true),
    ('00000000-0000-7000-9000-000000000019', NULL, 'other',             'Other',             'Uncategorized or general financial movements',               'other',      'tag',          true, true)
ON CONFLICT DO NOTHING;

-- 3. Verified Merchant Classifications (platform-governed merchant MCC & vertical taxonomy).
CREATE TABLE verified_merchant_classifications (
    merchant_id           uuid        PRIMARY KEY,
    mcc                   text        NOT NULL DEFAULT '',
    merchant_display_name text        NOT NULL DEFAULT '',
    category_id           uuid        NOT NULL REFERENCES financial_categories (id),
    verified_source       text        NOT NULL DEFAULT 'platform_registry',
    confidence_bps        integer     NOT NULL DEFAULT 9500 CHECK (confidence_bps BETWEEN 0 AND 10000),
    updated_at            timestamptz NOT NULL DEFAULT now()
);

-- 4. Explainable Categorization Rules (tenant custom rules + deterministic system rules).
CREATE TABLE categorization_rules (
    id                         uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id                  uuid,
    name                       text        NOT NULL CHECK (char_length(trim(name)) BETWEEN 1 AND 120),
    category_id                uuid        NOT NULL REFERENCES financial_categories (id),
    priority                   integer     NOT NULL DEFAULT 100 CHECK (priority BETWEEN 1 AND 10000),
    match_merchant_id          uuid,
    match_mcc                  text        NOT NULL DEFAULT '',
    match_source_type          text        NOT NULL DEFAULT '',
    match_payment_method       text        NOT NULL DEFAULT '',
    match_description_contains text        NOT NULL DEFAULT '',
    match_metadata_key         text        NOT NULL DEFAULT '',
    match_metadata_value       text        NOT NULL DEFAULT '',
    confidence_bps             integer     NOT NULL DEFAULT 9000 CHECK (confidence_bps BETWEEN 0 AND 10000),
    is_active                  boolean     NOT NULL DEFAULT true,
    created_by                 text        NOT NULL DEFAULT '',
    created_at                 timestamptz NOT NULL DEFAULT now(),
    updated_at                 timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX categorization_rules_eval_idx
    ON categorization_rules (tenant_id, is_active, priority ASC, created_at ASC);

-- Deterministic system-level rules (priority 500..900 so tenant rules 1..499 or explicit precedence always win).
INSERT INTO categorization_rules (
    id, tenant_id, name, category_id, priority,
    match_source_type, match_description_contains, confidence_bps, created_by
) VALUES
    ('00000000-0000-7000-9100-000000000001', NULL, 'Completed refunds -> Refunds',
     '00000000-0000-7000-9000-000000000018', 500, 'payment_refund', '', 9800, 'system'),
    ('00000000-0000-7000-9100-000000000002', NULL, 'Escrow refunds -> Refunds',
     '00000000-0000-7000-9000-000000000018', 505, 'escrow_refund', '', 9800, 'system'),
    ('00000000-0000-7000-9100-000000000003', NULL, 'Wallet transfers -> Transfers',
     '00000000-0000-7000-9000-000000000016', 510, 'transfer', '', 9700, 'system'),
    ('00000000-0000-7000-9100-000000000004', NULL, 'Subscription invoices -> Subscriptions',
     '00000000-0000-7000-9000-000000000012', 520, 'invoice', '', 9500, 'system'),
    ('00000000-0000-7000-9100-000000000005', NULL, 'FX conversions -> Investments',
     '00000000-0000-7000-9000-000000000015', 530, 'fx_conversion', '', 9000, 'system'),
    ('00000000-0000-7000-9100-000000000006', NULL, 'Wallet deposits -> Salary and Income',
     '00000000-0000-7000-9000-000000000014', 540, 'deposit', '', 8800, 'system'),
    ('00000000-0000-7000-9100-000000000007', NULL, 'Keyword grocery/supermarket -> Groceries',
     '00000000-0000-7000-9000-000000000003', 700, '', 'grocery', 8200, 'system'),
    ('00000000-0000-7000-9100-000000000008', NULL, 'Keyword restaurant/dining/cafe -> Food and Dining',
     '00000000-0000-7000-9000-000000000002', 710, '', 'restaurant', 8200, 'system'),
    ('00000000-0000-7000-9100-000000000009', NULL, 'Keyword flight/hotel/airline -> Travel',
     '00000000-0000-7000-9000-000000000005', 720, '', 'airline', 8200, 'system'),
    ('00000000-0000-7000-9100-000000000010', NULL, 'Keyword utility/electric/internet -> Utilities',
     '00000000-0000-7000-9000-000000000009', 730, '', 'utility', 8200, 'system')
ON CONFLICT DO NOTHING;

-- 5. Per-Transaction Categorization Assignments (with manual override preservation).
CREATE TABLE transaction_categories (
    id                   uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id            uuid        NOT NULL,
    transaction_ref_type text        NOT NULL CHECK (transaction_ref_type IN (
        'ledger_tx', 'payment', 'transfer', 'payment_refund',
        'escrow_hold', 'escrow_release', 'escrow_refund',
        'payout', 'dispute_adjustment', 'fx_conversion', 'deposit', 'invoice'
    )),
    transaction_ref_id   uuid        NOT NULL,
    category_id          uuid        NOT NULL REFERENCES financial_categories (id),
    source               text        NOT NULL CHECK (source IN (
        'user_override', 'tenant_rule', 'verified_merchant', 'system_rule', 'ai_classifier', 'uncategorized'
    )),
    rule_id              uuid        REFERENCES categorization_rules (id),
    confidence_bps       integer     NOT NULL CHECK (confidence_bps BETWEEN 0 AND 10000),
    explanation          text        NOT NULL DEFAULT '',
    user_overridden      boolean     NOT NULL DEFAULT false,
    overridden_by        uuid,
    overridden_at        timestamptz,
    assigned_at          timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, transaction_ref_type, transaction_ref_id)
);

CREATE INDEX transaction_categories_ref_idx
    ON transaction_categories (transaction_ref_id, tenant_id);
CREATE INDEX transaction_categories_cat_idx
    ON transaction_categories (tenant_id, category_id, assigned_at DESC);

-- 6. Event Consumer Idempotency & Durable Checkpoints.
CREATE TABLE analytics_processed_events (
    source_stream text        NOT NULL CHECK (source_stream IN ('WALLET', 'TRANSFER')),
    event_id      uuid        NOT NULL,
    event_type    text        NOT NULL,
    aggregate_id  uuid        NOT NULL,
    stream_seq    bigint      NOT NULL DEFAULT 0,
    status        text        NOT NULL DEFAULT 'processed' CHECK (status IN ('processed', 'ignored', 'dead_letter')),
    error_message text        NOT NULL DEFAULT '',
    processed_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (source_stream, event_id)
);

CREATE INDEX analytics_processed_events_dead_idx
    ON analytics_processed_events (status, processed_at DESC)
    WHERE status = 'dead_letter';

CREATE TABLE analytics_processing_checkpoints (
    consumer_name    text        PRIMARY KEY,
    source_stream    text        NOT NULL DEFAULT '',
    last_seq         bigint      NOT NULL DEFAULT 0,
    last_event_id    uuid,
    last_occurred_at timestamptz,
    cursor_metadata  jsonb       NOT NULL DEFAULT '{}'::jsonb,
    updated_at       timestamptz NOT NULL DEFAULT now()
);

-- 7. Normalized Multi-Perspective Transaction Facts Read Model (derived; never mutates ledger).
CREATE TABLE analytics_transaction_facts (
    id                    uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    fact_key              text        NOT NULL UNIQUE CHECK (fact_key <> ''),
    tenant_id             uuid        NOT NULL,
    actor_role            text        NOT NULL CHECK (actor_role IN ('merchant', 'customer', 'wallet_owner', 'platform')),
    account_id            uuid        REFERENCES accounts (id),
    counterparty_id       uuid,
    source_type           text        NOT NULL CHECK (source_type IN (
        'deposit', 'transfer', 'fx_conversion', 'payment', 'payment_refund',
        'invoice', 'escrow_hold', 'escrow_release', 'escrow_refund',
        'payout', 'dispute', 'dispute_adjustment'
    )),
    source_id             uuid        NOT NULL,
    ledger_transaction_id uuid        REFERENCES transactions (id),
    status                text        NOT NULL CHECK (status IN (
        'initiated', 'pending', 'authorized', 'completed', 'failed',
        'reversed', 'refunded', 'disputed', 'held', 'released'
    )),
    direction             text        NOT NULL CHECK (direction IN ('inflow', 'outflow', 'hold', 'release', 'fee', 'neutral')),
    metric_bucket         text        NOT NULL CHECK (metric_bucket IN (
        'incoming_funds', 'outgoing_funds', 'completed_payment', 'refund', 'fee',
        'wallet_transfer_in', 'wallet_transfer_out', 'escrow_hold', 'escrow_release',
        'payout', 'dispute_debit', 'dispute_recovery', 'fx_conversion'
    )),
    amount_minor          bigint      NOT NULL CHECK (amount_minor > 0),
    fee_minor             bigint      NOT NULL DEFAULT 0 CHECK (fee_minor >= 0),
    currency              text        NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    payment_method        text        NOT NULL DEFAULT '',
    provider              text        NOT NULL DEFAULT '',
    mcc                   text        NOT NULL DEFAULT '',
    description           text        NOT NULL DEFAULT '',
    category_id           uuid        REFERENCES financial_categories (id),
    is_self_transfer      boolean     NOT NULL DEFAULT false,
    exclude_from_budget   boolean     NOT NULL DEFAULT false,
    occurred_at           timestamptz NOT NULL,
    occurred_date_utc     date        GENERATED ALWAYS AS ((occurred_at AT TIME ZONE 'UTC')::date) STORED,
    fx_quote_id           uuid        REFERENCES fx_quotes (id),
    fx_rate_scaled        bigint,
    fx_rate_currency      text        NOT NULL DEFAULT '',
    fx_rate_source        text        NOT NULL DEFAULT '',
    fx_rate_at            timestamptz,
    source_event_id       uuid,
    metadata              jsonb       NOT NULL DEFAULT '{}'::jsonb,
    created_at            timestamptz NOT NULL DEFAULT now(),
    updated_at            timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX analytics_facts_tenant_role_time_idx
    ON analytics_transaction_facts (tenant_id, actor_role, currency, occurred_at DESC, id DESC);
CREATE INDEX analytics_facts_tenant_status_bucket_idx
    ON analytics_transaction_facts (tenant_id, status, metric_bucket, occurred_at DESC);
CREATE INDEX analytics_facts_tenant_cat_time_idx
    ON analytics_transaction_facts (tenant_id, category_id, occurred_at DESC)
    WHERE category_id IS NOT NULL;
CREATE INDEX analytics_facts_source_idx
    ON analytics_transaction_facts (source_type, source_id);
CREATE INDEX analytics_facts_ledger_tx_idx
    ON analytics_transaction_facts (ledger_transaction_id)
    WHERE ledger_transaction_id IS NOT NULL;

-- 8. Pre-Aggregated Read Models (Daily, Monthly, and Category Spending).
CREATE TABLE analytics_daily_metrics (
    metric_date               date        NOT NULL,
    tenant_id                 uuid        NOT NULL,
    actor_role                text        NOT NULL CHECK (actor_role IN ('merchant', 'customer', 'wallet_owner', 'platform')),
    currency                  text        NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    incoming_funds_minor      bigint      NOT NULL DEFAULT 0,
    outgoing_funds_minor      bigint      NOT NULL DEFAULT 0,
    completed_payments_minor  bigint      NOT NULL DEFAULT 0,
    refunds_minor             bigint      NOT NULL DEFAULT 0,
    fees_minor                bigint      NOT NULL DEFAULT 0,
    wallet_transfers_in_minor bigint      NOT NULL DEFAULT 0,
    wallet_transfers_out_minor bigint     NOT NULL DEFAULT 0,
    escrow_held_minor         bigint      NOT NULL DEFAULT 0,
    escrow_released_minor     bigint      NOT NULL DEFAULT 0,
    payouts_minor             bigint      NOT NULL DEFAULT 0,
    dispute_debits_minor      bigint      NOT NULL DEFAULT 0,
    dispute_recoveries_minor  bigint      NOT NULL DEFAULT 0,
    completed_count           bigint      NOT NULL DEFAULT 0,
    failed_count              bigint      NOT NULL DEFAULT 0,
    pending_count             bigint      NOT NULL DEFAULT 0,
    refund_count              bigint      NOT NULL DEFAULT 0,
    dispute_count             bigint      NOT NULL DEFAULT 0,
    max_tx_minor              bigint      NOT NULL DEFAULT 0,
    min_tx_minor              bigint      NOT NULL DEFAULT 0,
    updated_at                timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (metric_date, tenant_id, actor_role, currency)
);

CREATE INDEX analytics_daily_metrics_tenant_cur_idx
    ON analytics_daily_metrics (tenant_id, currency, metric_date DESC);

CREATE TABLE analytics_monthly_metrics (
    metric_month               date        NOT NULL,
    tenant_id                  uuid        NOT NULL,
    actor_role                 text        NOT NULL CHECK (actor_role IN ('merchant', 'customer', 'wallet_owner', 'platform')),
    currency                   text        NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    incoming_funds_minor       bigint      NOT NULL DEFAULT 0,
    outgoing_funds_minor       bigint      NOT NULL DEFAULT 0,
    completed_payments_minor   bigint      NOT NULL DEFAULT 0,
    refunds_minor              bigint      NOT NULL DEFAULT 0,
    fees_minor                 bigint      NOT NULL DEFAULT 0,
    wallet_transfers_in_minor  bigint      NOT NULL DEFAULT 0,
    wallet_transfers_out_minor bigint      NOT NULL DEFAULT 0,
    escrow_held_minor          bigint      NOT NULL DEFAULT 0,
    escrow_released_minor      bigint      NOT NULL DEFAULT 0,
    payouts_minor              bigint      NOT NULL DEFAULT 0,
    dispute_debits_minor       bigint      NOT NULL DEFAULT 0,
    dispute_recoveries_minor   bigint      NOT NULL DEFAULT 0,
    completed_count            bigint      NOT NULL DEFAULT 0,
    failed_count               bigint      NOT NULL DEFAULT 0,
    pending_count              bigint      NOT NULL DEFAULT 0,
    refund_count               bigint      NOT NULL DEFAULT 0,
    dispute_count              bigint      NOT NULL DEFAULT 0,
    max_tx_minor               bigint      NOT NULL DEFAULT 0,
    min_tx_minor               bigint      NOT NULL DEFAULT 0,
    updated_at                 timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (metric_month, tenant_id, actor_role, currency)
);

CREATE INDEX analytics_monthly_metrics_tenant_cur_idx
    ON analytics_monthly_metrics (tenant_id, currency, metric_month DESC);

CREATE TABLE analytics_category_spending (
    metric_date          date        NOT NULL,
    tenant_id            uuid        NOT NULL,
    actor_role           text        NOT NULL CHECK (actor_role IN ('merchant', 'customer', 'wallet_owner', 'platform')),
    category_id          uuid        NOT NULL REFERENCES financial_categories (id),
    currency             text        NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    gross_spending_minor bigint      NOT NULL DEFAULT 0,
    refund_offset_minor  bigint      NOT NULL DEFAULT 0,
    tx_count             bigint      NOT NULL DEFAULT 0,
    updated_at           timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (metric_date, tenant_id, actor_role, category_id, currency)
);

CREATE INDEX analytics_cat_spending_tenant_date_idx
    ON analytics_category_spending (tenant_id, currency, metric_date DESC);

-- 9. Historical FX Rate Valuation Snapshots (for reproducible multi-currency reporting).
CREATE TABLE analytics_fx_rates (
    base_currency  text        NOT NULL CHECK (base_currency ~ '^[A-Z]{3}$'),
    quote_currency text        NOT NULL CHECK (quote_currency ~ '^[A-Z]{3}$'),
    rate_scaled    bigint      NOT NULL CHECK (rate_scaled > 0),
    rate_source    text        NOT NULL DEFAULT 'fx_provider',
    captured_at    timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (base_currency, quote_currency, captured_at),
    CHECK (base_currency <> quote_currency)
);

CREATE INDEX analytics_fx_rates_lookup_idx
    ON analytics_fx_rates (base_currency, quote_currency, captured_at DESC);

-- 10. Budgets, Historical Immutable Periods & Deduplicated Alert History.
CREATE TABLE budget_profiles (
    id                     uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id              uuid        NOT NULL,
    owner_user_id          uuid        NOT NULL,
    name                   text        NOT NULL CHECK (char_length(trim(name)) BETWEEN 1 AND 120),
    category_id            uuid        REFERENCES financial_categories (id),
    target_merchant_id     uuid,
    currency               text        NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    limit_amount_minor     bigint      NOT NULL CHECK (limit_amount_minor > 0),
    period_type            text        NOT NULL CHECK (period_type IN ('weekly', 'monthly', 'custom')),
    custom_start_at        timestamptz,
    custom_end_at          timestamptz,
    timezone               text        NOT NULL DEFAULT 'UTC',
    alert_thresholds_pct   integer[]   NOT NULL DEFAULT ARRAY[50, 75, 90, 100]::integer[],
    include_refunds_offset boolean     NOT NULL DEFAULT true,
    status                 text        NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE', 'PAUSED', 'ARCHIVED')),
    version                bigint      NOT NULL DEFAULT 1 CHECK (version > 0),
    idempotency_key        text        NOT NULL DEFAULT '',
    created_at             timestamptz NOT NULL DEFAULT now(),
    updated_at             timestamptz NOT NULL DEFAULT now(),
    CHECK (period_type <> 'custom' OR (custom_start_at IS NOT NULL AND custom_end_at IS NOT NULL AND custom_end_at > custom_start_at))
);

CREATE UNIQUE INDEX budget_profiles_idem_uq
    ON budget_profiles (tenant_id, idempotency_key) WHERE idempotency_key <> '';
CREATE INDEX budget_profiles_tenant_status_idx
    ON budget_profiles (tenant_id, status, currency, updated_at DESC);

CREATE TABLE budget_periods (
    id                     uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    budget_id              uuid        NOT NULL REFERENCES budget_profiles (id),
    tenant_id              uuid        NOT NULL,
    profile_version        bigint      NOT NULL,
    period_start           timestamptz NOT NULL,
    period_end             timestamptz NOT NULL,
    limit_amount_minor     bigint      NOT NULL CHECK (limit_amount_minor > 0),
    currency               text        NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    category_id            uuid        REFERENCES financial_categories (id),
    target_merchant_id     uuid,
    include_refunds_offset boolean     NOT NULL DEFAULT true,
    spent_minor            bigint      NOT NULL DEFAULT 0,
    refunded_minor         bigint      NOT NULL DEFAULT 0,
    net_spent_minor        bigint      NOT NULL DEFAULT 0,
    status                 text        NOT NULL DEFAULT 'OPEN' CHECK (status IN ('OPEN', 'CLOSED', 'PAUSED')),
    last_evaluated_at      timestamptz,
    created_at             timestamptz NOT NULL DEFAULT now(),
    updated_at             timestamptz NOT NULL DEFAULT now(),
    CHECK (period_end > period_start),
    UNIQUE (budget_id, period_start, period_end)
);

CREATE INDEX budget_periods_tenant_window_idx
    ON budget_periods (tenant_id, status, period_start DESC, period_end DESC);

CREATE TABLE budget_alert_history (
    id                 uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    budget_id          uuid        NOT NULL REFERENCES budget_profiles (id),
    budget_period_id   uuid        NOT NULL REFERENCES budget_periods (id),
    tenant_id          uuid        NOT NULL,
    threshold_pct      integer     NOT NULL CHECK (threshold_pct > 0),
    utilization_bps    bigint      NOT NULL,
    spent_minor        bigint      NOT NULL,
    limit_amount_minor bigint      NOT NULL,
    currency           text        NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    outbox_event_id    uuid,
    delivery_status    text        NOT NULL DEFAULT 'QUEUED' CHECK (delivery_status IN ('QUEUED', 'SENT', 'SKIPPED_PREF', 'FAILED')),
    triggered_at       timestamptz NOT NULL DEFAULT now(),
    UNIQUE (budget_period_id, threshold_pct)
);

CREATE INDEX budget_alert_history_budget_idx
    ON budget_alert_history (budget_id, triggered_at DESC);

-- 11. Savings Goals & Append-Only Contribution Ledger/Tracking Records.
CREATE TABLE savings_goals (
    id                   uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id            uuid        NOT NULL,
    owner_user_id        uuid        NOT NULL,
    name                 text        NOT NULL CHECK (char_length(trim(name)) BETWEEN 1 AND 120),
    description          text        NOT NULL DEFAULT '',
    target_amount_minor  bigint      NOT NULL CHECK (target_amount_minor > 0),
    current_amount_minor bigint      NOT NULL DEFAULT 0 CHECK (current_amount_minor >= 0),
    currency             text        NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    target_date          timestamptz,
    linked_wallet_id     uuid        REFERENCES accounts (id),
    funding_mode         text        NOT NULL DEFAULT 'tracking_only' CHECK (funding_mode IN ('tracking_only', 'wallet_transfer')),
    status               text        NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE', 'COMPLETED', 'PAUSED', 'CANCELLED', 'EXPIRED')),
    version              bigint      NOT NULL DEFAULT 1 CHECK (version > 0),
    idempotency_key      text        NOT NULL DEFAULT '',
    completed_at         timestamptz,
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX savings_goals_idem_uq
    ON savings_goals (tenant_id, idempotency_key) WHERE idempotency_key <> '';
CREATE INDEX savings_goals_tenant_status_idx
    ON savings_goals (tenant_id, status, updated_at DESC);

CREATE TABLE savings_goal_contributions (
    id                    uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    goal_id               uuid        NOT NULL REFERENCES savings_goals (id),
    tenant_id             uuid        NOT NULL,
    actor_id              uuid        NOT NULL,
    contribution_mode     text        NOT NULL CHECK (contribution_mode IN ('tracking_only', 'wallet_transfer')),
    amount_minor          bigint      NOT NULL CHECK (amount_minor > 0),
    currency              text        NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    source_wallet_id      uuid        REFERENCES accounts (id),
    destination_wallet_id uuid        REFERENCES accounts (id),
    ledger_transaction_id uuid        REFERENCES transactions (id),
    note                  text        NOT NULL DEFAULT '',
    idempotency_key       text        NOT NULL,
    created_at            timestamptz NOT NULL DEFAULT now(),
    UNIQUE (goal_id, idempotency_key),
    CHECK ((contribution_mode = 'wallet_transfer') = (ledger_transaction_id IS NOT NULL))
);

CREATE INDEX savings_goal_contributions_goal_idx
    ON savings_goal_contributions (goal_id, created_at DESC);

-- 12. Historical Backfill & Analytics Reconciliation Audit Models.
CREATE TABLE analytics_backfill_jobs (
    id                       uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    requested_by             text        NOT NULL,
    tenant_id                uuid,
    source_stream            text        NOT NULL DEFAULT 'all' CHECK (source_stream IN (
        'all', 'payments', 'payment_refunds', 'transfers_entries', 'escrow', 'payouts', 'dispute_adjustments'
    )),
    batch_size               integer     NOT NULL DEFAULT 200 CHECK (batch_size BETWEEN 1 AND 2000),
    dry_run                  boolean     NOT NULL DEFAULT false,
    status                   text        NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING', 'RUNNING', 'COMPLETED', 'FAILED')),
    cursor_state             jsonb       NOT NULL DEFAULT '{}'::jsonb,
    scanned_count            bigint      NOT NULL DEFAULT 0,
    inserted_facts_count     bigint      NOT NULL DEFAULT 0,
    skipped_duplicates_count bigint      NOT NULL DEFAULT 0,
    error_message            text        NOT NULL DEFAULT '',
    started_at               timestamptz,
    completed_at             timestamptz,
    created_at               timestamptz NOT NULL DEFAULT now(),
    updated_at               timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX analytics_backfill_jobs_status_idx
    ON analytics_backfill_jobs (status, created_at DESC);

CREATE TABLE analytics_reconciliation_runs (
    id                  uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id           uuid,
    triggered_by        text        NOT NULL,
    status              text        NOT NULL CHECK (status IN ('RUNNING', 'MATCHED', 'EXCEPTIONS_FOUND', 'FAILED')),
    checked_payments    integer     NOT NULL DEFAULT 0,
    checked_refunds     integer     NOT NULL DEFAULT 0,
    checked_adjustments integer     NOT NULL DEFAULT 0,
    checked_ledger_days integer     NOT NULL DEFAULT 0,
    exceptions_count    integer     NOT NULL DEFAULT 0,
    summary             jsonb       NOT NULL DEFAULT '{}'::jsonb,
    started_at          timestamptz NOT NULL DEFAULT now(),
    completed_at        timestamptz
);

CREATE INDEX analytics_recon_runs_time_idx
    ON analytics_reconciliation_runs (started_at DESC);

CREATE TABLE analytics_reconciliation_exceptions (
    id               uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    run_id           uuid        NOT NULL REFERENCES analytics_reconciliation_runs (id),
    tenant_id        uuid,
    source_type      text        NOT NULL,
    source_id        uuid,
    currency         text        NOT NULL DEFAULT '',
    mismatch_type    text        NOT NULL CHECK (mismatch_type IN (
        'missing_fact', 'amount_mismatch', 'status_mismatch', 'currency_mismatch',
        'duplicate_processing', 'metric_drift', 'incomplete_historical_data'
    )),
    severity         text        NOT NULL DEFAULT 'high' CHECK (severity IN ('low', 'medium', 'high', 'critical')),
    expected_value   text        NOT NULL DEFAULT '',
    actual_value     text        NOT NULL DEFAULT '',
    details          jsonb       NOT NULL DEFAULT '{}'::jsonb,
    status           text        NOT NULL DEFAULT 'OPEN' CHECK (status IN ('OPEN', 'ACKNOWLEDGED', 'RESOLVED', 'IGNORED')),
    resolution_notes text        NOT NULL DEFAULT '',
    resolved_by      text        NOT NULL DEFAULT '',
    resolved_at      timestamptz,
    created_at       timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX analytics_recon_exc_status_idx
    ON analytics_reconciliation_exceptions (status, severity, created_at DESC);

-- 13. Least-Privilege Runtime Permissions for wallet_app (Local PG & Neon Compatible).
GRANT SELECT, INSERT, UPDATE ON
    tenant_analytics_preferences,
    financial_categories,
    verified_merchant_classifications,
    categorization_rules,
    transaction_categories,
    analytics_processed_events,
    analytics_processing_checkpoints,
    analytics_transaction_facts,
    analytics_daily_metrics,
    analytics_monthly_metrics,
    analytics_category_spending,
    analytics_fx_rates,
    budget_profiles,
    budget_periods,
    savings_goals,
    analytics_backfill_jobs,
    analytics_reconciliation_runs,
    analytics_reconciliation_exceptions
    TO wallet_app;

GRANT SELECT, INSERT ON
    budget_alert_history,
    savings_goal_contributions
    TO wallet_app;

REVOKE UPDATE, DELETE ON
    budget_alert_history,
    savings_goal_contributions
    FROM wallet_app;

GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO wallet_app;

COMMIT;
