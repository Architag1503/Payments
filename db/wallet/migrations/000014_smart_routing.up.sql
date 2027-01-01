BEGIN;

-- Registered external payment providers and their configurable capability metadata.
CREATE TABLE providers (
    id                      uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    provider_code           text        NOT NULL UNIQUE CHECK (provider_code ~ '^[a-z][a-z0-9_]{1,63}$'),
    display_name            text        NOT NULL CHECK (display_name <> ''),
    enabled                 boolean     NOT NULL DEFAULT true,
    environment             text        NOT NULL DEFAULT 'sandbox'
                                        CHECK (environment IN ('sandbox', 'production')),
    priority                integer     NOT NULL DEFAULT 100 CHECK (priority > 0),
    supported_currencies    text[]      NOT NULL DEFAULT ARRAY[]::text[],
    supported_methods       text[]      NOT NULL DEFAULT ARRAY[]::text[],
    supported_regions       text[]      NOT NULL DEFAULT ARRAY['GLOBAL']::text[],
    min_amount              bigint      NOT NULL DEFAULT 50 CHECK (min_amount > 0),
    max_amount              bigint      NOT NULL DEFAULT 100000000 CHECK (max_amount >= min_amount),
    merchant_account_req    boolean     NOT NULL DEFAULT false,
    supports_refunds        boolean     NOT NULL DEFAULT false,
    supports_capture        boolean     NOT NULL DEFAULT false,
    supports_recurring      boolean     NOT NULL DEFAULT false,
    capacity_per_minute     integer     NOT NULL DEFAULT 1000 CHECK (capacity_per_minute > 0),
    restrictions            jsonb       NOT NULL DEFAULT '{}'::jsonb,
    circuit_config          jsonb       NOT NULL DEFAULT '{}'::jsonb,
    capability_version      integer     NOT NULL DEFAULT 1 CHECK (capability_version > 0),
    created_at              timestamptz NOT NULL DEFAULT now(),
    updated_at              timestamptz NOT NULL DEFAULT now()
);

-- Provider merchant/platform account mappings (references only; raw credentials are never stored in DB).
CREATE TABLE provider_accounts (
    id                   uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    provider_id          uuid        NOT NULL REFERENCES providers (id),
    merchant_id          uuid,
    external_account_ref text        NOT NULL CHECK (external_account_ref <> ''),
    config_secret_ref    text        NOT NULL DEFAULT '',
    environment          text        NOT NULL DEFAULT 'sandbox'
                                     CHECK (environment IN ('sandbox', 'production')),
    status               text        NOT NULL DEFAULT 'active'
                                     CHECK (status IN ('active', 'disabled', 'suspended')),
    weight_override      integer     CHECK (weight_override IS NULL OR weight_override > 0),
    priority_override    integer     CHECK (priority_override IS NULL OR priority_override > 0),
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX provider_accounts_scope_idx
    ON provider_accounts (provider_id, coalesce(merchant_id, '00000000-0000-0000-0000-000000000000'::uuid), environment);

-- Explicit, verified commercial or test fee schedules used by cost-aware routing.
CREATE TABLE provider_fee_schedules (
    id             uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    provider_id    uuid        NOT NULL REFERENCES providers (id),
    currency       text        NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    payment_method text        NOT NULL CHECK (payment_method ~ '^[a-z][a-z0-9_]{1,63}$'),
    percentage_bps integer     NOT NULL CHECK (percentage_bps >= 0 AND percentage_bps <= 10000),
    fixed_fee      bigint      NOT NULL DEFAULT 0 CHECK (fixed_fee >= 0),
    version        integer     NOT NULL DEFAULT 1 CHECK (version > 0),
    active         boolean     NOT NULL DEFAULT true,
    effective_at   timestamptz NOT NULL DEFAULT now(),
    expires_at     timestamptz,
    created_by     text        NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (provider_id, currency, payment_method, version)
);

CREATE INDEX provider_fee_schedules_active_idx
    ON provider_fee_schedules (provider_id, currency, payment_method)
    WHERE active = true;

-- Configurable, versioned routing policies at platform, method, currency, region, or merchant scope.
CREATE TABLE routing_policies (
    id             uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    name           text        NOT NULL CHECK (name <> ''),
    scope          text        NOT NULL
                               CHECK (scope IN ('platform_default', 'merchant', 'payment_method', 'currency', 'region', 'merchant_method', 'merchant_currency')),
    merchant_id    uuid,
    payment_method text        NOT NULL DEFAULT '',
    currency       text        NOT NULL DEFAULT '',
    region         text        NOT NULL DEFAULT '',
    strategy       text        NOT NULL
                               CHECK (strategy IN ('priority', 'weighted', 'cost', 'success_rate', 'latency', 'health', 'hybrid')),
    config         jsonb       NOT NULL DEFAULT '{}'::jsonb,
    version        integer     NOT NULL DEFAULT 1 CHECK (version > 0),
    active         boolean     NOT NULL DEFAULT false,
    effective_at   timestamptz NOT NULL DEFAULT now(),
    created_by     text        NOT NULL DEFAULT '',
    updated_by     text        NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    CHECK ((scope IN ('merchant', 'merchant_method', 'merchant_currency')) = (merchant_id IS NOT NULL))
);

CREATE UNIQUE INDEX routing_policies_active_scope_idx
    ON routing_policies (
        scope,
        coalesce(merchant_id, '00000000-0000-0000-0000-000000000000'::uuid),
        payment_method,
        currency,
        region
    )
    WHERE active = true;

CREATE INDEX routing_policies_merchant_idx
    ON routing_policies (merchant_id, updated_at DESC)
    WHERE merchant_id IS NOT NULL;

-- Immutable version history for every routing policy create/update/activation change.
CREATE TABLE routing_policy_versions (
    id            uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    policy_id     uuid        NOT NULL REFERENCES routing_policies (id),
    version       integer     NOT NULL CHECK (version > 0),
    scope         text        NOT NULL,
    strategy      text        NOT NULL,
    config        jsonb       NOT NULL,
    active        boolean     NOT NULL,
    changed_by    text        NOT NULL DEFAULT '',
    change_reason text        NOT NULL DEFAULT '',
    created_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (policy_id, version)
);

-- Immutable audit trail of every smart routing evaluation and failover choice.
CREATE TABLE routing_decisions (
    id                       uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    payment_id               uuid        NOT NULL REFERENCES payments (id),
    merchant_id              uuid        NOT NULL,
    policy_id                uuid        REFERENCES routing_policies (id),
    policy_version           integer     NOT NULL DEFAULT 1,
    strategy                 text        NOT NULL,
    selected_provider_code   text        NOT NULL DEFAULT '',
    selected_account_id      uuid        REFERENCES provider_accounts (id),
    selection_reason         text        NOT NULL DEFAULT '',
    eligible_providers       jsonb       NOT NULL DEFAULT '[]'::jsonb,
    ineligible_providers     jsonb       NOT NULL DEFAULT '[]'::jsonb,
    provider_scores          jsonb       NOT NULL DEFAULT '[]'::jsonb,
    metrics_snapshot         jsonb       NOT NULL DEFAULT '{}'::jsonb,
    failover_from_attempt_id bigint,
    correlation_id           text        NOT NULL DEFAULT '',
    created_at               timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX routing_decisions_payment_idx
    ON routing_decisions (payment_id, created_at ASC, id ASC);
CREATE INDEX routing_decisions_merchant_created_idx
    ON routing_decisions (merchant_id, created_at DESC, id DESC);
CREATE INDEX routing_decisions_provider_created_idx
    ON routing_decisions (selected_provider_code, created_at DESC);

-- Extend payments and provider_attempts safely for multi-provider routing & unknown outcomes.
ALTER TABLE payments DROP CONSTRAINT IF EXISTS payments_payment_method_check;
ALTER TABLE payments ADD CONSTRAINT payments_payment_method_check
    CHECK (payment_method ~ '^[a-z][a-z0-9_]{1,63}$');

ALTER TABLE payments
    ADD COLUMN region              text    NOT NULL DEFAULT '',
    ADD COLUMN routing_decision_id uuid    REFERENCES routing_decisions (id),
    ADD COLUMN attempt_count       integer NOT NULL DEFAULT 0 CHECK (attempt_count >= 0);

ALTER TABLE provider_attempts DROP CONSTRAINT IF EXISTS provider_attempts_status_check;
ALTER TABLE provider_attempts ADD CONSTRAINT provider_attempts_status_check
    CHECK (status IN ('succeeded', 'pending', 'failed', 'timeout', 'unknown'));

ALTER TABLE provider_attempts
    ADD COLUMN routing_decision_id   uuid        REFERENCES routing_decisions (id),
    ADD COLUMN provider_account_id   uuid        REFERENCES provider_accounts (id),
    ADD COLUMN idempotency_key       text        NOT NULL DEFAULT '',
    ADD COLUMN request_fingerprint   text        NOT NULL DEFAULT '',
    ADD COLUMN error_classification  text        NOT NULL DEFAULT '',
    ADD COLUMN response_metadata     jsonb       NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN started_at            timestamptz NOT NULL DEFAULT now(),
    ADD COLUMN completed_at          timestamptz;

CREATE INDEX provider_attempts_provider_created_idx
    ON provider_attempts (provider, created_at DESC, id DESC);
CREATE INDEX provider_attempts_status_created_idx
    ON provider_attempts (status, created_at DESC)
    WHERE status IN ('timeout', 'unknown', 'failed');

-- Shared persistent backing state for provider circuit breakers alongside Redis coordination.
CREATE TABLE provider_circuit_states (
    provider_code        text        PRIMARY KEY,
    state                text        NOT NULL DEFAULT 'CLOSED'
                                     CHECK (state IN ('CLOSED', 'OPEN', 'HALF_OPEN')),
    failure_count        integer     NOT NULL DEFAULT 0 CHECK (failure_count >= 0),
    consecutive_failures integer     NOT NULL DEFAULT 0 CHECK (consecutive_failures >= 0),
    half_open_probes     integer     NOT NULL DEFAULT 0 CHECK (half_open_probes >= 0),
    half_open_successes  integer     NOT NULL DEFAULT 0 CHECK (half_open_successes >= 0),
    opened_at            timestamptz,
    open_until           timestamptz,
    last_failure_at      timestamptz,
    last_success_at      timestamptz,
    last_failure_reason  text        NOT NULL DEFAULT '',
    updated_at           timestamptz NOT NULL DEFAULT now()
);

-- Immutable history of circuit-breaker transitions and manual admin resets.
CREATE TABLE circuit_breaker_events (
    id             bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    provider_code  text        NOT NULL,
    previous_state text        NOT NULL,
    new_state      text        NOT NULL,
    reason         text        NOT NULL DEFAULT '',
    failure_count  integer     NOT NULL DEFAULT 0,
    actor          text        NOT NULL DEFAULT 'system',
    created_at     timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX circuit_breaker_events_provider_idx
    ON circuit_breaker_events (provider_code, id DESC);

-- Time-windowed provider health snapshots (separating customer declines from infra errors).
CREATE TABLE provider_health_snapshots (
    provider_code         text        NOT NULL,
    environment           text        NOT NULL CHECK (environment IN ('sandbox', 'production')),
    payment_method        text        NOT NULL DEFAULT '',
    currency              text        NOT NULL DEFAULT '',
    window_label          text        NOT NULL CHECK (window_label IN ('5m', '15m', '1h', '24h', '7d')),
    total_attempts        integer     NOT NULL DEFAULT 0,
    succeeded_attempts    integer     NOT NULL DEFAULT 0,
    failed_attempts       integer     NOT NULL DEFAULT 0,
    declined_attempts     integer     NOT NULL DEFAULT 0,
    timeout_attempts      integer     NOT NULL DEFAULT 0,
    unknown_outcomes      integer     NOT NULL DEFAULT 0,
    rate_limited_attempts integer     NOT NULL DEFAULT 0,
    p50_latency_ms        integer     NOT NULL DEFAULT 0,
    p95_latency_ms        integer     NOT NULL DEFAULT 0,
    p99_latency_ms        integer     NOT NULL DEFAULT 0,
    last_success_at       timestamptz,
    last_failure_at       timestamptz,
    updated_at            timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (provider_code, environment, payment_method, currency, window_label)
);

-- Append-only administrative audit log in wallet database for routing/provider control actions.
CREATE TABLE audit_log (
    id         bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    at         timestamptz NOT NULL DEFAULT now(),
    actor      text        NOT NULL,
    action     text        NOT NULL,
    target     text        NOT NULL,
    details    jsonb       NOT NULL DEFAULT '{}'::jsonb,
    client     text        NOT NULL DEFAULT '',
    request_id text        NOT NULL DEFAULT '',
    trace_id   text        NOT NULL DEFAULT ''
);

-- Least-privilege runtime permissions for wallet_app.
GRANT SELECT, INSERT, UPDATE, DELETE ON
    providers, provider_accounts, provider_fee_schedules,
    routing_policies, provider_circuit_states, provider_health_snapshots
    TO wallet_app;

GRANT SELECT, INSERT ON
    routing_policy_versions, routing_decisions, circuit_breaker_events, audit_log
    TO wallet_app;

REVOKE UPDATE, DELETE ON
    routing_policy_versions, routing_decisions, circuit_breaker_events, audit_log
    FROM wallet_app;

GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO wallet_app;

COMMIT;
