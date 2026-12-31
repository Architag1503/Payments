BEGIN;

-- 1. Escrow & split-payment system ledger accounts (five supported currencies).
INSERT INTO accounts (kind, name, currency, normal_balance) VALUES
    ('system', 'escrow_clearing', 'EUR', 'credit'),
    ('system', 'escrow_clearing', 'GBP', 'credit'),
    ('system', 'escrow_clearing', 'INR', 'credit'),
    ('system', 'escrow_clearing', 'JPY', 'credit'),
    ('system', 'escrow_clearing', 'USD', 'credit'),
    ('system', 'escrow_holds', 'EUR', 'credit'),
    ('system', 'escrow_holds', 'GBP', 'credit'),
    ('system', 'escrow_holds', 'INR', 'credit'),
    ('system', 'escrow_holds', 'JPY', 'credit'),
    ('system', 'escrow_holds', 'USD', 'credit'),
    ('system', 'refund_liability', 'EUR', 'credit'),
    ('system', 'refund_liability', 'GBP', 'credit'),
    ('system', 'refund_liability', 'INR', 'credit'),
    ('system', 'refund_liability', 'JPY', 'credit'),
    ('system', 'refund_liability', 'USD', 'credit'),
    ('system', 'beneficiary_payable', 'EUR', 'credit'),
    ('system', 'beneficiary_payable', 'GBP', 'credit'),
    ('system', 'beneficiary_payable', 'INR', 'credit'),
    ('system', 'beneficiary_payable', 'JPY', 'credit'),
    ('system', 'beneficiary_payable', 'USD', 'credit'),
    ('system', 'escrow_fees', 'EUR', 'credit'),
    ('system', 'escrow_fees', 'GBP', 'credit'),
    ('system', 'escrow_fees', 'INR', 'credit'),
    ('system', 'escrow_fees', 'JPY', 'credit'),
    ('system', 'escrow_fees', 'USD', 'credit')
ON CONFLICT (name, currency) WHERE kind = 'system' DO NOTHING;

-- 2. Extend provider capability metadata for authorization, delayed/partial capture,
-- partial refunds, split settlement, managed beneficiaries, and payout orchestration.
ALTER TABLE providers
    ADD COLUMN supports_authorization        boolean NOT NULL DEFAULT true,
    ADD COLUMN supports_delayed_capture      boolean NOT NULL DEFAULT false,
    ADD COLUMN supports_partial_capture      boolean NOT NULL DEFAULT false,
    ADD COLUMN supports_partial_refunds      boolean NOT NULL DEFAULT false,
    ADD COLUMN supports_split_settlement     boolean NOT NULL DEFAULT false,
    ADD COLUMN supports_managed_beneficiaries boolean NOT NULL DEFAULT false,
    ADD COLUMN supports_payouts              boolean NOT NULL DEFAULT false,
    ADD COLUMN supports_payout_status_lookup boolean NOT NULL DEFAULT false,
    ADD COLUMN supports_payout_reversal      boolean NOT NULL DEFAULT false;

UPDATE providers
SET supports_authorization = true,
    supports_delayed_capture = true,
    supports_partial_capture = true,
    supports_partial_refunds = true,
    supports_split_settlement = true,
    supports_managed_beneficiaries = true,
    supports_payouts = true,
    supports_payout_status_lookup = true,
    supports_payout_reversal = false,
    capability_version = capability_version + 1,
    updated_at = now()
WHERE provider_code IN ('sandbox', 'sandbox_a');

UPDATE providers
SET supports_authorization = true,
    supports_delayed_capture = true,
    supports_partial_capture = false,
    supports_partial_refunds = true,
    supports_split_settlement = false,
    supports_managed_beneficiaries = true,
    supports_payouts = true,
    supports_payout_status_lookup = true,
    supports_payout_reversal = false,
    capability_version = capability_version + 1,
    updated_at = now()
WHERE provider_code = 'sandbox_b';

-- 3. Beneficiaries (tokenized provider references or internal Paynest wallets; zero raw bank credentials).
CREATE TABLE beneficiaries (
    id                       uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    merchant_id              uuid        NOT NULL,
    display_name             text        NOT NULL CHECK (display_name <> ''),
    beneficiary_type         text        NOT NULL
                                         CHECK (beneficiary_type IN ('merchant', 'partner', 'vendor', 'platform', 'sub_merchant')),
    settlement_mode          text        NOT NULL
                                         CHECK (settlement_mode IN ('wallet', 'provider_payout')),
    wallet_id                uuid,
    currency                 text        NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    provider_code            text        NOT NULL DEFAULT '',
    provider_beneficiary_ref text        NOT NULL DEFAULT '',
    payout_method            text        NOT NULL DEFAULT '',
    kyc_status               text        NOT NULL DEFAULT 'pending'
                                         CHECK (kyc_status IN ('pending', 'verified', 'rejected', 'suspended')),
    status                   text        NOT NULL DEFAULT 'active'
                                         CHECK (status IN ('active', 'inactive')),
    metadata                 jsonb       NOT NULL DEFAULT '{}'::jsonb,
    created_at               timestamptz NOT NULL DEFAULT now(),
    updated_at               timestamptz NOT NULL DEFAULT now(),
    CHECK (settlement_mode <> 'wallet' OR wallet_id IS NOT NULL),
    CHECK (settlement_mode <> 'provider_payout' OR (provider_code <> '' AND provider_beneficiary_ref <> '')),
    FOREIGN KEY (wallet_id, currency) REFERENCES accounts (id, currency)
);

CREATE INDEX beneficiaries_merchant_created_idx
    ON beneficiaries (merchant_id, created_at DESC, id DESC);
CREATE INDEX beneficiaries_merchant_active_idx
    ON beneficiaries (merchant_id, status, kyc_status);

-- 4. Split Payment Configurations, Immutable Versions & Rules.
CREATE TABLE split_configurations (
    id                       uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    merchant_id              uuid        NOT NULL,
    name                     text        NOT NULL CHECK (name <> ''),
    description              text        NOT NULL DEFAULT '',
    currency                 text        NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    active                   boolean     NOT NULL DEFAULT true,
    current_version          integer     NOT NULL DEFAULT 1 CHECK (current_version > 0),
    platform_fee_bps         integer     NOT NULL DEFAULT 0 CHECK (platform_fee_bps >= 0 AND platform_fee_bps <= 10000),
    platform_fee_fixed_minor bigint      NOT NULL DEFAULT 0 CHECK (platform_fee_fixed_minor >= 0),
    platform_fee_mode        text        NOT NULL DEFAULT 'none'
                                         CHECK (platform_fee_mode IN ('none', 'deduct_before_split', 'allocate_in_split')),
    remainder_policy         text        NOT NULL DEFAULT 'first_priority'
                                         CHECK (remainder_policy IN ('designated_beneficiary', 'first_priority', 'largest_share', 'merchant', 'exact_match')),
    remainder_beneficiary_id uuid        REFERENCES beneficiaries (id),
    rounding_mode            text        NOT NULL DEFAULT 'floor_with_remainder'
                                         CHECK (rounding_mode IN ('floor_with_remainder', 'half_up_with_remainder')),
    effective_at             timestamptz NOT NULL DEFAULT now(),
    created_at               timestamptz NOT NULL DEFAULT now(),
    updated_at               timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX split_configurations_merchant_idx
    ON split_configurations (merchant_id, created_at DESC, id DESC);

CREATE TABLE split_configuration_versions (
    id                       uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    split_config_id          uuid        NOT NULL REFERENCES split_configurations (id),
    version                  integer     NOT NULL CHECK (version > 0),
    currency                 text        NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    platform_fee_bps         integer     NOT NULL DEFAULT 0 CHECK (platform_fee_bps >= 0 AND platform_fee_bps <= 10000),
    platform_fee_fixed_minor bigint      NOT NULL DEFAULT 0 CHECK (platform_fee_fixed_minor >= 0),
    platform_fee_mode        text        NOT NULL,
    remainder_policy         text        NOT NULL,
    remainder_beneficiary_id uuid,
    rounding_mode            text        NOT NULL,
    rules_snapshot           jsonb       NOT NULL,
    active                   boolean     NOT NULL,
    effective_at             timestamptz NOT NULL,
    created_by               text        NOT NULL DEFAULT '',
    created_at               timestamptz NOT NULL DEFAULT now(),
    UNIQUE (split_config_id, version)
);

CREATE TABLE split_configuration_rules (
    id                 uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    split_config_id    uuid        NOT NULL REFERENCES split_configurations (id),
    version            integer     NOT NULL CHECK (version > 0),
    beneficiary_id     uuid        NOT NULL REFERENCES beneficiaries (id),
    allocation_type    text        NOT NULL CHECK (allocation_type IN ('percentage', 'fixed', 'remainder')),
    percentage_bps     integer     NOT NULL DEFAULT 0 CHECK (percentage_bps >= 0 AND percentage_bps <= 10000),
    percentage_exact   text        NOT NULL DEFAULT '',
    fixed_amount_minor bigint      NOT NULL DEFAULT 0 CHECK (fixed_amount_minor >= 0),
    priority           integer     NOT NULL DEFAULT 100 CHECK (priority > 0),
    created_at         timestamptz NOT NULL DEFAULT now(),
    UNIQUE (split_config_id, version, beneficiary_id),
    FOREIGN KEY (split_config_id, version) REFERENCES split_configuration_versions (split_config_id, version)
);

CREATE INDEX split_configuration_rules_cfg_ver_idx
    ON split_configuration_rules (split_config_id, version, priority ASC, beneficiary_id ASC);

-- Optional split configuration association on payment links.
ALTER TABLE payment_links
    ADD COLUMN split_config_id      uuid REFERENCES split_configurations (id),
    ADD COLUMN split_config_version integer;

-- 5. Escrow Arrangements (State Machine & Financial Conservation Invariants).
CREATE TABLE escrow_arrangements (
    id                     uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    merchant_id            uuid        NOT NULL,
    merchant_wallet_id     uuid        NOT NULL,
    customer_id            uuid,
    payer_wallet_id        uuid,
    payment_link_id        uuid        REFERENCES payment_links (id),
    primary_payment_id     uuid        REFERENCES payments (id),
    split_config_id        uuid        REFERENCES split_configurations (id),
    split_config_version   integer,
    title                  text        NOT NULL DEFAULT '',
    description            text        NOT NULL DEFAULT '',
    currency               text        NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    expected_amount        bigint      NOT NULL CHECK (expected_amount > 0),
    funded_amount          bigint      NOT NULL DEFAULT 0 CHECK (funded_amount >= 0),
    held_amount            bigint      NOT NULL DEFAULT 0 CHECK (held_amount >= 0),
    released_amount        bigint      NOT NULL DEFAULT 0 CHECK (released_amount >= 0),
    refunded_amount        bigint      NOT NULL DEFAULT 0 CHECK (refunded_amount >= 0),
    pending_release_amount bigint      NOT NULL DEFAULT 0 CHECK (pending_release_amount >= 0),
    pending_refund_amount  bigint      NOT NULL DEFAULT 0 CHECK (pending_refund_amount >= 0),
    funding_mode           text        NOT NULL DEFAULT 'internal_ledger_hold'
                                       CHECK (funding_mode IN ('internal_ledger_hold', 'provider_auth_hold')),
    settlement_mode        text        NOT NULL DEFAULT 'paynest_orchestrated'
                                       CHECK (settlement_mode IN ('paynest_orchestrated', 'provider_split')),
    auto_hold              boolean     NOT NULL DEFAULT true,
    status                 text        NOT NULL DEFAULT 'CREATED'
                                       CHECK (status IN (
                                           'CREATED', 'AWAITING_PAYMENT', 'FUNDED', 'HELD',
                                           'PARTIALLY_RELEASED', 'RELEASE_PENDING', 'RELEASED',
                                           'REFUND_PENDING', 'PARTIALLY_REFUNDED', 'REFUNDED',
                                           'DISPUTED', 'EXPIRED', 'CANCELLED', 'FAILED'
                                       )),
    pre_dispute_status     text        NOT NULL DEFAULT '',
    dispute_reason         text        NOT NULL DEFAULT '',
    disputed_at            timestamptz,
    dispute_resolved_at    timestamptz,
    dispute_resolution     text        NOT NULL DEFAULT '',
    provider_code          text        NOT NULL DEFAULT '',
    provider_auth_ref      text        NOT NULL DEFAULT '',
    auth_status            text        NOT NULL DEFAULT ''
                                       CHECK (auth_status IN ('', 'AUTHORIZED', 'CAPTURED', 'VOIDED', 'EXPIRED')),
    auth_expires_at        timestamptz,
    release_condition      text        NOT NULL DEFAULT 'merchant_or_ops_approval',
    funding_tx_id          uuid        REFERENCES transactions (id),
    expires_at             timestamptz NOT NULL,
    funded_at              timestamptz,
    held_at                timestamptz,
    cancelled_at           timestamptz,
    expired_at             timestamptz,
    idempotency_key        text        NOT NULL DEFAULT '',
    version                integer     NOT NULL DEFAULT 1 CHECK (version > 0),
    metadata               jsonb       NOT NULL DEFAULT '{}'::jsonb,
    created_at             timestamptz NOT NULL DEFAULT now(),
    updated_at             timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (merchant_wallet_id, currency) REFERENCES accounts (id, currency),
    FOREIGN KEY (payer_wallet_id, currency) REFERENCES accounts (id, currency),
    CHECK (released_amount + refunded_amount + pending_release_amount + pending_refund_amount <= funded_amount),
    CHECK (held_amount <= funded_amount)
);

CREATE UNIQUE INDEX escrow_arrangements_merchant_idem_idx
    ON escrow_arrangements (merchant_id, idempotency_key)
    WHERE idempotency_key <> '';
CREATE UNIQUE INDEX escrow_arrangements_link_idx
    ON escrow_arrangements (payment_link_id)
    WHERE payment_link_id IS NOT NULL;
CREATE INDEX escrow_arrangements_merchant_created_idx
    ON escrow_arrangements (merchant_id, created_at DESC, id DESC);
CREATE INDEX escrow_arrangements_customer_created_idx
    ON escrow_arrangements (customer_id, created_at DESC, id DESC)
    WHERE customer_id IS NOT NULL;
CREATE INDEX escrow_arrangements_expiry_idx
    ON escrow_arrangements (expires_at)
    WHERE status IN ('CREATED', 'AWAITING_PAYMENT');
CREATE INDEX escrow_arrangements_auth_expiry_idx
    ON escrow_arrangements (auth_expires_at)
    WHERE auth_status = 'AUTHORIZED' AND auth_expires_at IS NOT NULL;

-- Extend existing payments table cleanly for escrow-linked payments.
ALTER TABLE payments
    ADD COLUMN escrow_id uuid REFERENCES escrow_arrangements (id);

ALTER TABLE payments DROP CONSTRAINT IF EXISTS payments_origin_check;
ALTER TABLE payments ADD CONSTRAINT payments_origin_check
    CHECK (
        checkout_session_id IS NOT NULL
        OR (subscription_id IS NOT NULL AND billing_cycle_id IS NOT NULL AND invoice_id IS NOT NULL)
        OR escrow_id IS NOT NULL
    );

CREATE UNIQUE INDEX payments_escrow_active_or_succeeded_idx
    ON payments (escrow_id)
    WHERE escrow_id IS NOT NULL AND status IN ('CREATED', 'PENDING', 'PROCESSING', 'SUCCEEDED');

CREATE INDEX payments_escrow_created_idx
    ON payments (escrow_id, created_at DESC)
    WHERE escrow_id IS NOT NULL;

-- 6. Ledger-backed Escrow Holds.
CREATE TABLE escrow_holds (
    id                uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    escrow_id         uuid        NOT NULL REFERENCES escrow_arrangements (id),
    source_account_id uuid        NOT NULL,
    wallet_id         uuid,
    amount            bigint      NOT NULL CHECK (amount > 0),
    remaining_amount  bigint      NOT NULL CHECK (remaining_amount >= 0 AND remaining_amount <= amount),
    currency          text        NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    status            text        NOT NULL DEFAULT 'HELD'
                                  CHECK (status IN ('HELD', 'PARTIALLY_SETTLED', 'SETTLED')),
    hold_tx_id        uuid        NOT NULL UNIQUE REFERENCES transactions (id),
    idempotency_key   text        NOT NULL DEFAULT '',
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (source_account_id, currency) REFERENCES accounts (id, currency),
    UNIQUE (escrow_id, idempotency_key)
);

CREATE INDEX escrow_holds_escrow_idx ON escrow_holds (escrow_id, created_at ASC);

-- 7. Escrow Releases & Refunds.
CREATE TABLE escrow_releases (
    id                   uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    escrow_id            uuid        NOT NULL REFERENCES escrow_arrangements (id),
    merchant_id          uuid        NOT NULL,
    amount               bigint      NOT NULL CHECK (amount > 0),
    platform_fee_amount  bigint      NOT NULL DEFAULT 0 CHECK (platform_fee_amount >= 0),
    distributable_amount bigint      NOT NULL CHECK (distributable_amount >= 0 AND distributable_amount + platform_fee_amount = amount),
    currency             text        NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    release_type         text        NOT NULL CHECK (release_type IN ('full', 'partial', 'dispute_resolution')),
    status               text        NOT NULL DEFAULT 'PENDING'
                                     CHECK (status IN ('PENDING', 'PROCESSING', 'SUCCEEDED', 'FAILED')),
    split_config_id      uuid        REFERENCES split_configurations (id),
    split_config_version integer,
    ledger_tx_id         uuid        UNIQUE REFERENCES transactions (id),
    actor_type           text        NOT NULL,
    actor_id             text        NOT NULL,
    reason               text        NOT NULL DEFAULT '',
    idempotency_key      text        NOT NULL,
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    completed_at         timestamptz,
    UNIQUE (escrow_id, idempotency_key)
);

CREATE INDEX escrow_releases_escrow_idx ON escrow_releases (escrow_id, created_at ASC);

CREATE TABLE escrow_refunds (
    id                    uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    escrow_id             uuid        NOT NULL REFERENCES escrow_arrangements (id),
    merchant_id           uuid        NOT NULL,
    payment_id            uuid        REFERENCES payments (id),
    amount                bigint      NOT NULL CHECK (amount > 0),
    currency              text        NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    refund_type           text        NOT NULL CHECK (refund_type IN ('full', 'partial', 'dispute_resolution')),
    destination_type      text        NOT NULL CHECK (destination_type IN ('paynest_wallet', 'provider_refund')),
    destination_wallet_id uuid,
    provider_code         text        NOT NULL DEFAULT '',
    provider_refund_ref   text        NOT NULL DEFAULT '',
    status                text        NOT NULL DEFAULT 'PENDING'
                                      CHECK (status IN ('PENDING', 'PROCESSING', 'SUCCEEDED', 'FAILED', 'UNKNOWN', 'REQUIRES_RECONCILIATION')),
    reserve_tx_id         uuid        REFERENCES transactions (id),
    settle_tx_id          uuid        REFERENCES transactions (id),
    failure_code          text        NOT NULL DEFAULT '',
    failure_reason        text        NOT NULL DEFAULT '',
    lease_owner           text        NOT NULL DEFAULT '',
    lease_expires_at      timestamptz,
    fencing_token         bigint      NOT NULL DEFAULT 0 CHECK (fencing_token >= 0),
    next_attempt_at       timestamptz,
    attempt_count         integer     NOT NULL DEFAULT 0 CHECK (attempt_count >= 0),
    actor_type            text        NOT NULL,
    actor_id              text        NOT NULL,
    reason                text        NOT NULL DEFAULT '',
    idempotency_key       text        NOT NULL,
    created_at            timestamptz NOT NULL DEFAULT now(),
    updated_at            timestamptz NOT NULL DEFAULT now(),
    completed_at          timestamptz,
    UNIQUE (escrow_id, idempotency_key)
);

CREATE INDEX escrow_refunds_escrow_idx ON escrow_refunds (escrow_id, created_at ASC);
CREATE INDEX escrow_refunds_due_idx ON escrow_refunds (next_attempt_at, id)
    WHERE status IN ('PENDING', 'UNKNOWN', 'REQUIRES_RECONCILIATION');

-- 8. Immutable Split Allocation Snapshots.
CREATE TABLE split_allocations (
    id                   uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    escrow_id            uuid        REFERENCES escrow_arrangements (id),
    escrow_release_id    uuid        REFERENCES escrow_releases (id),
    payment_id           uuid        REFERENCES payments (id),
    merchant_id          uuid        NOT NULL,
    split_config_id      uuid        REFERENCES split_configurations (id),
    split_config_version integer,
    beneficiary_id       uuid        REFERENCES beneficiaries (id),
    beneficiary_type     text        NOT NULL,
    settlement_mode      text        NOT NULL CHECK (settlement_mode IN ('wallet', 'provider_payout', 'platform_fee')),
    target_wallet_id     uuid,
    allocation_type      text        NOT NULL,
    allocation_value     text        NOT NULL,
    amount               bigint      NOT NULL CHECK (amount >= 0),
    currency             text        NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    priority             integer     NOT NULL DEFAULT 100,
    is_remainder         boolean     NOT NULL DEFAULT false,
    rule_snapshot        jsonb       NOT NULL DEFAULT '{}'::jsonb,
    created_at           timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX split_allocations_escrow_idx ON split_allocations (escrow_id, created_at ASC);
CREATE INDEX split_allocations_release_idx ON split_allocations (escrow_release_id, priority ASC);
CREATE INDEX split_allocations_payment_idx ON split_allocations (payment_id) WHERE payment_id IS NOT NULL;

-- 9. Beneficiary Payout Instructions & Append-Only Attempt Logs.
CREATE TABLE payout_instructions (
    id                       uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    escrow_id                uuid        REFERENCES escrow_arrangements (id),
    escrow_release_id        uuid        REFERENCES escrow_releases (id),
    split_allocation_id      uuid        NOT NULL UNIQUE REFERENCES split_allocations (id),
    merchant_id              uuid        NOT NULL,
    beneficiary_id           uuid        NOT NULL REFERENCES beneficiaries (id),
    settlement_mode          text        NOT NULL CHECK (settlement_mode IN ('wallet', 'provider_payout')),
    wallet_id                uuid,
    provider_code            text        NOT NULL DEFAULT '',
    provider_beneficiary_ref text        NOT NULL DEFAULT '',
    payout_method            text        NOT NULL DEFAULT '',
    amount                   bigint      NOT NULL CHECK (amount > 0),
    currency                 text        NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    status                   text        NOT NULL DEFAULT 'NOT_STARTED'
                                         CHECK (status IN (
                                             'NOT_STARTED', 'QUEUED', 'PROCESSING', 'PENDING',
                                             'SUCCEEDED', 'FAILED', 'UNKNOWN', 'REQUIRES_RECONCILIATION',
                                             'REVERSED', 'CANCELLED'
                                         )),
    provider_payout_ref      text        NOT NULL DEFAULT '',
    idempotency_key          text        NOT NULL UNIQUE,
    reserve_tx_id            uuid        REFERENCES transactions (id),
    settlement_tx_id         uuid        REFERENCES transactions (id),
    reversal_tx_id           uuid        REFERENCES transactions (id),
    attempt_count            integer     NOT NULL DEFAULT 0 CHECK (attempt_count >= 0),
    max_attempts             integer     NOT NULL DEFAULT 5 CHECK (max_attempts > 0),
    next_attempt_at          timestamptz,
    lease_owner              text        NOT NULL DEFAULT '',
    lease_expires_at         timestamptz,
    fencing_token            bigint      NOT NULL DEFAULT 0 CHECK (fencing_token >= 0),
    failure_code             text        NOT NULL DEFAULT '',
    failure_reason           text        NOT NULL DEFAULT '',
    safe_metadata            jsonb       NOT NULL DEFAULT '{}'::jsonb,
    created_at               timestamptz NOT NULL DEFAULT now(),
    updated_at               timestamptz NOT NULL DEFAULT now(),
    completed_at             timestamptz,
    CHECK ((status <> 'SUCCEEDED' OR settlement_tx_id IS NOT NULL) AND (status IN ('SUCCEEDED', 'REVERSED') OR settlement_tx_id IS NULL)),
    CHECK (status <> 'REVERSED' OR (reversal_tx_id IS NOT NULL AND settlement_tx_id IS NOT NULL))
);

CREATE UNIQUE INDEX payout_instructions_provider_ref_idx
    ON payout_instructions (provider_code, provider_payout_ref)
    WHERE provider_payout_ref <> '';
CREATE INDEX payout_instructions_merchant_created_idx
    ON payout_instructions (merchant_id, created_at DESC, id DESC);
CREATE INDEX payout_instructions_due_idx
    ON payout_instructions (next_attempt_at, id)
    WHERE status IN ('QUEUED', 'FAILED', 'UNKNOWN', 'REQUIRES_RECONCILIATION');
CREATE INDEX payout_instructions_lease_idx
    ON payout_instructions (lease_expires_at, id)
    WHERE status = 'PROCESSING';

CREATE TABLE payout_attempts (
    id                   bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    payout_id            uuid        NOT NULL REFERENCES payout_instructions (id),
    attempt_number       integer     NOT NULL CHECK (attempt_number > 0),
    provider_code        text        NOT NULL,
    operation            text        NOT NULL,
    idempotency_key      text        NOT NULL,
    provider_payout_ref  text        NOT NULL DEFAULT '',
    status               text        NOT NULL
                                     CHECK (status IN ('succeeded', 'pending', 'failed', 'timeout', 'unknown', 'reversed')),
    error_code           text        NOT NULL DEFAULT '',
    error_message        text        NOT NULL DEFAULT '',
    error_classification text        NOT NULL DEFAULT '',
    response_metadata    jsonb       NOT NULL DEFAULT '{}'::jsonb,
    latency_ms           integer     NOT NULL DEFAULT 0,
    created_at           timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX payout_attempts_payout_idx ON payout_attempts (payout_id, id ASC);

-- 10. Append-Only Escrow Audit & Workflow Events.
CREATE TABLE escrow_events (
    id             bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    escrow_id      uuid        NOT NULL REFERENCES escrow_arrangements (id),
    merchant_id    uuid        NOT NULL,
    event_type     text        NOT NULL CHECK (event_type <> ''),
    from_status    text        NOT NULL DEFAULT '',
    to_status      text        NOT NULL DEFAULT '',
    actor_type     text        NOT NULL CHECK (actor_type <> ''),
    actor_id       text        NOT NULL DEFAULT '',
    reason         text        NOT NULL DEFAULT '',
    metadata       jsonb       NOT NULL DEFAULT '{}'::jsonb,
    correlation_id text        NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX escrow_events_escrow_idx ON escrow_events (escrow_id, id ASC);

-- 11. Least-Privilege Runtime Permissions for wallet_app.
GRANT SELECT, INSERT, UPDATE, DELETE ON
    beneficiaries, split_configurations, split_configuration_rules,
    escrow_arrangements, escrow_holds, escrow_releases, escrow_refunds,
    payout_instructions
    TO wallet_app;

GRANT SELECT, INSERT ON
    split_configuration_versions, split_allocations, payout_attempts, escrow_events
    TO wallet_app;

REVOKE UPDATE, DELETE ON
    split_configuration_versions, split_allocations, payout_attempts, escrow_events
    FROM wallet_app;

GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO wallet_app;

COMMIT;
