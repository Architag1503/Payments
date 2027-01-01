BEGIN;

-- Merchant subscription plans defining recurring intervals, currency, and billing defaults.
CREATE TABLE subscription_plans (
    id                      uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    merchant_id             uuid        NOT NULL,
    merchant_wallet_id      uuid        NOT NULL,
    name                    text        NOT NULL CHECK (name <> ''),
    description             text        NOT NULL DEFAULT '',
    status                  text        NOT NULL DEFAULT 'active'
                                        CHECK (status IN ('active', 'inactive', 'archived')),
    billing_interval        text        NOT NULL
                                        CHECK (billing_interval IN ('daily', 'weekly', 'monthly', 'quarterly', 'semi_annually', 'annually')),
    interval_count          integer     NOT NULL DEFAULT 1 CHECK (interval_count > 0 AND interval_count <= 365),
    currency                text        NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    amount_minor            bigint      NOT NULL CHECK (amount_minor > 0),
    trial_days              integer     NOT NULL DEFAULT 0 CHECK (trial_days >= 0 AND trial_days <= 365),
    tax_mode                text        NOT NULL DEFAULT 'none'
                                        CHECK (tax_mode IN ('none', 'exclusive', 'inclusive', 'external')),
    tax_config_ref          text        NOT NULL DEFAULT '',
    billing_settings        jsonb       NOT NULL DEFAULT '{}'::jsonb,
    active_price_version_id uuid,
    version                 integer     NOT NULL DEFAULT 1 CHECK (version > 0),
    created_at              timestamptz NOT NULL DEFAULT now(),
    updated_at              timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (merchant_wallet_id, currency) REFERENCES accounts (id, currency)
);

CREATE INDEX subscription_plans_merchant_created_idx
    ON subscription_plans (merchant_id, created_at DESC, id DESC);
CREATE INDEX subscription_plans_merchant_status_idx
    ON subscription_plans (merchant_id, status);

-- Immutable versioned price snapshots so future price changes never silently alter existing agreements.
CREATE TABLE subscription_prices (
    id               uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    plan_id          uuid        NOT NULL REFERENCES subscription_plans (id),
    version          integer     NOT NULL CHECK (version > 0),
    amount_minor     bigint      NOT NULL CHECK (amount_minor > 0),
    currency         text        NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    billing_interval text        NOT NULL
                                 CHECK (billing_interval IN ('daily', 'weekly', 'monthly', 'quarterly', 'semi_annually', 'annually')),
    interval_count   integer     NOT NULL DEFAULT 1 CHECK (interval_count > 0 AND interval_count <= 365),
    trial_days       integer     NOT NULL DEFAULT 0 CHECK (trial_days >= 0 AND trial_days <= 365),
    effective_from   timestamptz NOT NULL DEFAULT now(),
    effective_until  timestamptz,
    status           text        NOT NULL DEFAULT 'active'
                                 CHECK (status IN ('active', 'inactive', 'archived')),
    created_at       timestamptz NOT NULL DEFAULT now(),
    UNIQUE (plan_id, version)
);

CREATE INDEX subscription_prices_plan_idx
    ON subscription_prices (plan_id, version DESC);

ALTER TABLE subscription_plans
    ADD CONSTRAINT subscription_plans_active_price_fk
    FOREIGN KEY (active_price_version_id) REFERENCES subscription_prices (id) DEFERRABLE INITIALLY DEFERRED;

-- Authorized recurring payment mandates or wallet auto-debit tokens (no raw PAN, CVV, or provider secrets).
CREATE TABLE payment_authorizations (
    id                   uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    merchant_id          uuid        NOT NULL,
    customer_id          uuid        NOT NULL,
    customer_email       text        NOT NULL DEFAULT '',
    payment_method       text        NOT NULL CHECK (payment_method ~ '^[a-z][a-z0-9_]{1,63}$'),
    provider_code        text        NOT NULL DEFAULT '',
    provider_token_ref   text        NOT NULL DEFAULT '',
    wallet_id            uuid,
    currency             text        NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    recurring_authorized boolean     NOT NULL DEFAULT false,
    consent_scope        text        NOT NULL DEFAULT 'one_time'
                                     CHECK (consent_scope IN ('one_time', 'recurring_subscription')),
    consent_given_at     timestamptz,
    status               text        NOT NULL DEFAULT 'active'
                                     CHECK (status IN ('active', 'revoked', 'expired')),
    expires_at           timestamptz,
    revoked_at           timestamptz,
    metadata             jsonb       NOT NULL DEFAULT '{}'::jsonb,
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    CHECK (payment_method <> 'paynest_wallet' OR wallet_id IS NOT NULL),
    CHECK (payment_method = 'paynest_wallet' OR provider_token_ref <> ''),
    CHECK (recurring_authorized = (consent_scope = 'recurring_subscription')),
    FOREIGN KEY (wallet_id, currency) REFERENCES accounts (id, currency)
);

CREATE INDEX payment_authorizations_customer_idx
    ON payment_authorizations (merchant_id, customer_id, status);

-- Configurable dunning / retry schedules at platform or merchant scope.
CREATE TABLE retry_policies (
    id                    uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    name                  text        NOT NULL CHECK (name <> ''),
    scope                 text        NOT NULL CHECK (scope IN ('platform_default', 'merchant')),
    merchant_id           uuid,
    retry_offsets_seconds integer[]   NOT NULL CHECK (cardinality(retry_offsets_seconds) >= 0 AND cardinality(retry_offsets_seconds) <= 10),
    max_retries           integer     NOT NULL CHECK (max_retries >= 0 AND max_retries <= 10),
    grace_period_seconds  integer     NOT NULL DEFAULT 604800 CHECK (grace_period_seconds >= 0),
    final_action          text        NOT NULL DEFAULT 'mark_unpaid'
                                      CHECK (final_action IN ('mark_unpaid', 'cancel', 'expire')),
    configuration         jsonb       NOT NULL DEFAULT '{}'::jsonb,
    version               integer     NOT NULL DEFAULT 1 CHECK (version > 0),
    active                boolean     NOT NULL DEFAULT true,
    created_at            timestamptz NOT NULL DEFAULT now(),
    updated_at            timestamptz NOT NULL DEFAULT now(),
    CHECK ((scope = 'merchant') = (merchant_id IS NOT NULL))
);

CREATE UNIQUE INDEX retry_policies_active_scope_idx
    ON retry_policies (scope, coalesce(merchant_id, '00000000-0000-0000-0000-000000000000'::uuid))
    WHERE active = true;

-- Default development/platform dunning schedule (1 day, 3 days, 5 days; max 3 retries).
INSERT INTO retry_policies (
    name, scope, merchant_id, retry_offsets_seconds, max_retries, grace_period_seconds, final_action, version, active
) VALUES (
    'default-dunning-schedule', 'platform_default', NULL, ARRAY[86400, 259200, 432000], 3, 777600, 'mark_unpaid', 1, true
);

-- Customer subscriptions with calendar-aware anchors, immutable price binding, and formal states.
CREATE TABLE subscriptions (
    id                          uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    merchant_id                 uuid        NOT NULL,
    merchant_wallet_id          uuid        NOT NULL,
    customer_id                 uuid        NOT NULL,
    customer_email              text        NOT NULL DEFAULT '',
    customer_name               text        NOT NULL DEFAULT '',
    plan_id                     uuid        NOT NULL REFERENCES subscription_plans (id),
    price_version_id            uuid        NOT NULL REFERENCES subscription_prices (id),
    status                      text        NOT NULL DEFAULT 'INCOMPLETE'
                                            CHECK (status IN ('INCOMPLETE', 'TRIALING', 'ACTIVE', 'PAST_DUE', 'PAUSED', 'CANCELLED', 'EXPIRED', 'UNPAID')),
    currency                    text        NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    amount_minor                bigint      NOT NULL CHECK (amount_minor > 0),
    billing_interval            text        NOT NULL
                                            CHECK (billing_interval IN ('daily', 'weekly', 'monthly', 'quarterly', 'semi_annually', 'annually')),
    interval_count              integer     NOT NULL DEFAULT 1 CHECK (interval_count > 0 AND interval_count <= 365),
    billing_anchor_day          integer     NOT NULL CHECK (billing_anchor_day >= 1 AND billing_anchor_day <= 31),
    billing_anchor              timestamptz NOT NULL,
    current_period_start        timestamptz NOT NULL,
    current_period_end          timestamptz NOT NULL,
    next_billing_at             timestamptz,
    trial_start                 timestamptz,
    trial_end                   timestamptz,
    cancel_at_period_end        boolean     NOT NULL DEFAULT false,
    cancelled_at                timestamptz,
    cancellation_reason         text        NOT NULL DEFAULT '',
    paused_at                   timestamptz,
    pause_reason                text        NOT NULL DEFAULT '',
    default_authorization_id    uuid        NOT NULL REFERENCES payment_authorizations (id),
    retry_policy_id             uuid        REFERENCES retry_policies (id),
    catchup_policy              text        NOT NULL DEFAULT 'charge_single_catchup'
                                            CHECK (catchup_policy IN ('skip_missed', 'charge_single_catchup', 'charge_all_missed')),
    proration_policy            text        NOT NULL DEFAULT 'next_cycle'
                                            CHECK (proration_policy IN ('none', 'next_cycle', 'immediate')),
    pending_plan_id             uuid        REFERENCES subscription_plans (id),
    pending_price_version_id    uuid        REFERENCES subscription_prices (id),
    pending_change_effective_at timestamptz,
    idempotency_key             text        NOT NULL DEFAULT '',
    version                     integer     NOT NULL DEFAULT 1 CHECK (version > 0),
    created_at                  timestamptz NOT NULL DEFAULT now(),
    updated_at                  timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (merchant_wallet_id, currency) REFERENCES accounts (id, currency),
    CHECK (current_period_end >= current_period_start)
);

CREATE UNIQUE INDEX subscriptions_merchant_idem_idx
    ON subscriptions (merchant_id, idempotency_key)
    WHERE idempotency_key <> '';
CREATE UNIQUE INDEX subscriptions_active_customer_plan_idx
    ON subscriptions (merchant_id, customer_id, plan_id)
    WHERE status IN ('INCOMPLETE', 'TRIALING', 'ACTIVE', 'PAST_DUE', 'PAUSED');
CREATE INDEX subscriptions_due_idx
    ON subscriptions (next_billing_at, id)
    WHERE status IN ('TRIALING', 'ACTIVE', 'PAST_DUE') AND next_billing_at IS NOT NULL;
CREATE INDEX subscriptions_merchant_created_idx
    ON subscriptions (merchant_id, created_at DESC, id DESC);
CREATE INDEX subscriptions_customer_created_idx
    ON subscriptions (customer_id, created_at DESC, id DESC);

-- Canonical billing cycles enforcing effectively-once financial identity per subscription period.
CREATE TABLE billing_cycles (
    id                 uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    subscription_id    uuid        NOT NULL REFERENCES subscriptions (id),
    merchant_id        uuid        NOT NULL,
    customer_id        uuid        NOT NULL,
    cycle_key          text        NOT NULL CHECK (cycle_key <> ''),
    period_start       timestamptz NOT NULL,
    period_end         timestamptz NOT NULL,
    billing_type       text        NOT NULL
                                   CHECK (billing_type IN ('initial', 'trial_conversion', 'recurring', 'proration_adjustment', 'catchup_recovery')),
    scheduled_at       timestamptz NOT NULL,
    status             text        NOT NULL DEFAULT 'PENDING'
                                   CHECK (status IN ('PENDING', 'INVOICED', 'PROCESSING', 'RETRY_SCHEDULED', 'AMBIGUOUS_PENDING', 'SUCCEEDED', 'FAILED', 'CANCELLED', 'SKIPPED')),
    invoice_id         uuid,
    payment_id         uuid,
    attempt_count      integer     NOT NULL DEFAULT 0 CHECK (attempt_count >= 0),
    max_attempts       integer     NOT NULL DEFAULT 4 CHECK (max_attempts > 0),
    next_retry_at      timestamptz,
    last_error_class   text        NOT NULL DEFAULT '',
    last_error_message text        NOT NULL DEFAULT '',
    idempotency_key    text        NOT NULL CHECK (idempotency_key <> ''),
    completed_at       timestamptz,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    CHECK (period_end >= period_start),
    UNIQUE (subscription_id, period_start, period_end, billing_type),
    UNIQUE (subscription_id, cycle_key),
    UNIQUE (idempotency_key)
);

CREATE INDEX billing_cycles_merchant_created_idx
    ON billing_cycles (merchant_id, created_at DESC, id DESC);
CREATE INDEX billing_cycles_status_retry_idx
    ON billing_cycles (status, next_retry_at)
    WHERE status IN ('RETRY_SCHEDULED', 'AMBIGUOUS_PENDING');

-- Durable job coordination with worker leases, expirations, and fencing tokens.
CREATE TABLE billing_jobs (
    id                        uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    billing_cycle_id          uuid        NOT NULL UNIQUE REFERENCES billing_cycles (id),
    subscription_id           uuid        NOT NULL REFERENCES subscriptions (id),
    merchant_id               uuid        NOT NULL,
    status                    text        NOT NULL DEFAULT 'QUEUED'
                                          CHECK (status IN ('QUEUED', 'CLAIMED', 'WAITING_RETRY', 'AWAITING_RECONCILIATION', 'COMPLETED', 'FAILED', 'CANCELLED')),
    available_at              timestamptz NOT NULL,
    lease_owner               text        NOT NULL DEFAULT '',
    lease_expires_at          timestamptz,
    fencing_token             bigint      NOT NULL DEFAULT 0 CHECK (fencing_token >= 0),
    attempts                  integer     NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    last_error_classification text        NOT NULL DEFAULT '',
    last_error                text        NOT NULL DEFAULT '',
    created_at                timestamptz NOT NULL DEFAULT now(),
    updated_at                timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX billing_jobs_available_idx
    ON billing_jobs (available_at, id)
    WHERE status IN ('QUEUED', 'WAITING_RETRY', 'AWAITING_RECONCILIATION');
CREATE INDEX billing_jobs_lease_expiry_idx
    ON billing_jobs (lease_expires_at, id)
    WHERE status = 'CLAIMED';

-- Concurrency-safe merchant invoice numbering sequence table.
CREATE TABLE invoice_sequences (
    merchant_id uuid   PRIMARY KEY,
    last_seq    bigint NOT NULL DEFAULT 0 CHECK (last_seq >= 0)
);

-- Financial invoices with immutable plan snapshots and settlement constraints.
CREATE TABLE invoices (
    id                uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    merchant_id       uuid        NOT NULL,
    customer_id       uuid        NOT NULL,
    subscription_id   uuid        NOT NULL REFERENCES subscriptions (id),
    billing_cycle_id  uuid        NOT NULL UNIQUE REFERENCES billing_cycles (id),
    invoice_number    text        NOT NULL CHECK (invoice_number <> ''),
    currency          text        NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    subtotal_minor    bigint      NOT NULL CHECK (subtotal_minor >= 0),
    discount_minor    bigint      NOT NULL DEFAULT 0 CHECK (discount_minor >= 0),
    tax_minor         bigint      NOT NULL DEFAULT 0 CHECK (tax_minor >= 0),
    total_minor       bigint      NOT NULL CHECK (total_minor >= 0),
    amount_paid_minor bigint      NOT NULL DEFAULT 0 CHECK (amount_paid_minor >= 0),
    amount_due_minor  bigint      NOT NULL CHECK (amount_due_minor >= 0),
    status            text        NOT NULL DEFAULT 'OPEN'
                                  CHECK (status IN ('DRAFT', 'OPEN', 'PAID', 'VOID', 'UNCOLLECTIBLE')),
    plan_snapshot     jsonb       NOT NULL DEFAULT '{}'::jsonb,
    issue_date        timestamptz NOT NULL,
    due_date          timestamptz NOT NULL,
    period_start      timestamptz NOT NULL,
    period_end        timestamptz NOT NULL,
    paid_at           timestamptz,
    voided_at         timestamptz,
    void_reason       text        NOT NULL DEFAULT '',
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    UNIQUE (merchant_id, invoice_number),
    CHECK (total_minor = subtotal_minor - discount_minor + tax_minor),
    CHECK (amount_paid_minor <= total_minor),
    CHECK ((status = 'PAID') = (paid_at IS NOT NULL)),
    CHECK ((status = 'VOID') = (voided_at IS NOT NULL))
);

CREATE INDEX invoices_merchant_created_idx
    ON invoices (merchant_id, created_at DESC, id DESC);
CREATE INDEX invoices_customer_created_idx
    ON invoices (customer_id, created_at DESC, id DESC);
CREATE INDEX invoices_subscription_idx
    ON invoices (subscription_id, created_at DESC, id DESC);

-- Prevent historical tampering with finalized/paid/voided invoice financials.
CREATE FUNCTION enforce_invoice_immutability() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.status IN ('PAID', 'VOID') THEN
        RAISE EXCEPTION 'immutable invoice % cannot be modified once status is %', OLD.id, OLD.status
            USING ERRCODE = 'check_violation';
    END IF;
    IF OLD.status <> 'DRAFT' THEN
        IF NEW.merchant_id IS DISTINCT FROM OLD.merchant_id
            OR NEW.customer_id IS DISTINCT FROM OLD.customer_id
            OR NEW.subscription_id IS DISTINCT FROM OLD.subscription_id
            OR NEW.billing_cycle_id IS DISTINCT FROM OLD.billing_cycle_id
            OR NEW.invoice_number IS DISTINCT FROM OLD.invoice_number
            OR NEW.currency IS DISTINCT FROM OLD.currency
            OR NEW.subtotal_minor IS DISTINCT FROM OLD.subtotal_minor
            OR NEW.discount_minor IS DISTINCT FROM OLD.discount_minor
            OR NEW.tax_minor IS DISTINCT FROM OLD.tax_minor
            OR NEW.total_minor IS DISTINCT FROM OLD.total_minor
            OR NEW.plan_snapshot IS DISTINCT FROM OLD.plan_snapshot
            OR NEW.issue_date IS DISTINCT FROM OLD.issue_date
            OR NEW.period_start IS DISTINCT FROM OLD.period_start
            OR NEW.period_end IS DISTINCT FROM OLD.period_end THEN
            RAISE EXCEPTION 'issued invoice % financial fields are immutable', OLD.id
                USING ERRCODE = 'check_violation';
        END IF;
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER invoices_immutability_trg
    BEFORE UPDATE ON invoices
    FOR EACH ROW EXECUTE FUNCTION enforce_invoice_immutability();

-- Append-only line items belonging to an immutable invoice.
CREATE TABLE invoice_line_items (
    id                uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    invoice_id        uuid        NOT NULL REFERENCES invoices (id),
    line_type         text        NOT NULL
                                  CHECK (line_type IN ('subscription', 'proration_credit', 'proration_charge', 'tax', 'discount')),
    description       text        NOT NULL CHECK (description <> ''),
    quantity          integer     NOT NULL DEFAULT 1 CHECK (quantity > 0),
    unit_amount_minor bigint      NOT NULL,
    subtotal_minor    bigint      NOT NULL,
    discount_minor    bigint      NOT NULL DEFAULT 0,
    tax_minor         bigint      NOT NULL DEFAULT 0,
    total_minor       bigint      NOT NULL,
    currency          text        NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    period_start      timestamptz NOT NULL,
    period_end        timestamptz NOT NULL,
    metadata          jsonb       NOT NULL DEFAULT '{}'::jsonb,
    created_at        timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX invoice_line_items_invoice_idx
    ON invoice_line_items (invoice_id, created_at ASC, id ASC);

-- Reuse existing payments infrastructure for subscription charges cleanly without a parallel payment table.
ALTER TABLE payments
    ALTER COLUMN payment_link_id DROP NOT NULL,
    ALTER COLUMN checkout_session_id DROP NOT NULL;

ALTER TABLE payments
    ADD COLUMN subscription_id          uuid REFERENCES subscriptions (id),
    ADD COLUMN billing_cycle_id         uuid REFERENCES billing_cycles (id),
    ADD COLUMN invoice_id               uuid REFERENCES invoices (id),
    ADD COLUMN payment_authorization_id uuid REFERENCES payment_authorizations (id);

ALTER TABLE payments ADD CONSTRAINT payments_origin_check
    CHECK (
        checkout_session_id IS NOT NULL
        OR (subscription_id IS NOT NULL AND billing_cycle_id IS NOT NULL AND invoice_id IS NOT NULL)
    );

-- Guarantees at most one active (CREATED/PENDING/PROCESSING) or SUCCEEDED payment per billing cycle.
CREATE UNIQUE INDEX payments_cycle_active_or_succeeded_idx
    ON payments (billing_cycle_id)
    WHERE billing_cycle_id IS NOT NULL AND status IN ('CREATED', 'PENDING', 'PROCESSING', 'SUCCEEDED');

CREATE INDEX payments_subscription_created_idx
    ON payments (subscription_id, created_at DESC)
    WHERE subscription_id IS NOT NULL;

-- Append-only billing collection attempt records linking billing cycles, invoices, payments, and retry timing.
CREATE TABLE billing_attempts (
    id                     uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    billing_cycle_id       uuid        NOT NULL REFERENCES billing_cycles (id),
    invoice_id             uuid        NOT NULL REFERENCES invoices (id),
    payment_id             uuid        REFERENCES payments (id),
    attempt_number         integer     NOT NULL CHECK (attempt_number > 0),
    authorization_id       uuid        NOT NULL REFERENCES payment_authorizations (id),
    provider_code          text        NOT NULL DEFAULT '',
    provider_reference     text        NOT NULL DEFAULT '',
    outcome                text        NOT NULL
                                       CHECK (outcome IN ('SUCCEEDED', 'FAILED', 'PENDING', 'UNKNOWN', 'CANCELLED')),
    failure_classification text        NOT NULL DEFAULT '',
    failure_code           text        NOT NULL DEFAULT '',
    failure_reason         text        NOT NULL DEFAULT '',
    idempotency_key        text        NOT NULL DEFAULT '',
    next_retry_at          timestamptz,
    created_at             timestamptz NOT NULL DEFAULT now(),
    UNIQUE (billing_cycle_id, attempt_number)
);

CREATE INDEX billing_attempts_cycle_idx
    ON billing_attempts (billing_cycle_id, attempt_number ASC);

-- Immutable lifecycle & recovery audit trail for subscriptions.
CREATE TABLE subscription_events (
    id              bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    subscription_id uuid        NOT NULL REFERENCES subscriptions (id),
    merchant_id     uuid        NOT NULL,
    event_type      text        NOT NULL CHECK (event_type <> ''),
    from_status     text        NOT NULL DEFAULT '',
    to_status       text        NOT NULL DEFAULT '',
    actor_type      text        NOT NULL CHECK (actor_type <> ''),
    actor_id        text        NOT NULL DEFAULT '',
    reason          text        NOT NULL DEFAULT '',
    metadata        jsonb       NOT NULL DEFAULT '{}'::jsonb,
    correlation_id  text        NOT NULL DEFAULT '',
    created_at      timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX subscription_events_sub_idx
    ON subscription_events (subscription_id, id ASC);

-- Least-privilege runtime permissions for wallet_app.
GRANT SELECT, INSERT, UPDATE, DELETE ON
    subscription_plans, subscription_prices, payment_authorizations,
    retry_policies, subscriptions, billing_cycles, billing_jobs,
    invoice_sequences, invoices
    TO wallet_app;

GRANT SELECT, INSERT ON
    invoice_line_items, billing_attempts, subscription_events
    TO wallet_app;

REVOKE UPDATE, DELETE ON
    invoice_line_items, billing_attempts, subscription_events
    FROM wallet_app;

GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO wallet_app;

COMMIT;
