BEGIN;

-- Merchant-created Payment Links for hosted checkout and Paynest wallet payments.
CREATE TABLE payment_links (
    id                 uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    public_id          text        NOT NULL UNIQUE CHECK (public_id <> ''),
    merchant_id        uuid        NOT NULL,
    merchant_wallet_id uuid        NOT NULL,
    title              text        NOT NULL DEFAULT '',
    description        text        NOT NULL DEFAULT '',
    amount             bigint      NOT NULL CHECK (amount > 0),
    currency           text        NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    allowed_methods    text[]      NOT NULL DEFAULT ARRAY['paynest_wallet', 'sandbox_card', 'sandbox_upi']::text[],
    reusable           boolean     NOT NULL DEFAULT false,
    status             text        NOT NULL DEFAULT 'active'
                                   CHECK (status IN ('active', 'completed', 'expired', 'deactivated')),
    customer_email     text        NOT NULL DEFAULT '',
    customer_name      text        NOT NULL DEFAULT '',
    metadata           jsonb       NOT NULL DEFAULT '{}'::jsonb,
    expires_at         timestamptz NOT NULL,
    deactivated_at     timestamptz,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (merchant_wallet_id, currency) REFERENCES accounts (id, currency)
);

CREATE INDEX payment_links_merchant_created_idx
    ON payment_links (merchant_id, created_at DESC, id DESC);
CREATE INDEX payment_links_active_expiry_idx
    ON payment_links (expires_at) WHERE status = 'active';

-- Checkout sessions tie a customer visit to a specific Payment Link using a
-- non-enumerable token whose SHA-256 hex digest is stored in token_hash.
CREATE TABLE checkout_sessions (
    id              uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    payment_link_id uuid        NOT NULL REFERENCES payment_links (id),
    merchant_id     uuid        NOT NULL,
    token_hash      text        NOT NULL UNIQUE CHECK (length(token_hash) = 64),
    status          text        NOT NULL DEFAULT 'open'
                                CHECK (status IN ('open', 'processing', 'completed', 'expired', 'cancelled')),
    customer_id     uuid,
    customer_email  text        NOT NULL DEFAULT '',
    customer_name   text        NOT NULL DEFAULT '',
    selected_method text        NOT NULL DEFAULT '',
    amount          bigint      NOT NULL CHECK (amount > 0),
    currency        text        NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    idempotency_key text        NOT NULL DEFAULT '',
    expires_at      timestamptz NOT NULL,
    completed_at    timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX checkout_sessions_link_idx
    ON checkout_sessions (payment_link_id, created_at DESC);
CREATE UNIQUE INDEX checkout_sessions_link_idem_idx
    ON checkout_sessions (payment_link_id, idempotency_key) WHERE idempotency_key <> '';
CREATE INDEX checkout_sessions_expiry_idx
    ON checkout_sessions (expires_at) WHERE status IN ('open', 'processing');

-- Payment records track individual payment execution attempts and enforce a
-- 1-to-1 invariant between SUCCEEDED payments and double-entry ledger transactions.
CREATE TABLE payments (
    id                      uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    payment_link_id         uuid        NOT NULL REFERENCES payment_links (id),
    checkout_session_id     uuid        NOT NULL REFERENCES checkout_sessions (id),
    merchant_id             uuid        NOT NULL,
    merchant_wallet_id      uuid        NOT NULL,
    customer_id             uuid,
    payer_wallet_id         uuid,
    amount                  bigint      NOT NULL CHECK (amount > 0),
    currency                text        NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    payment_method          text        NOT NULL CHECK (payment_method IN ('paynest_wallet', 'sandbox_card', 'sandbox_upi')),
    provider                text        NOT NULL CHECK (provider <> ''),
    provider_reference      text        NOT NULL DEFAULT '',
    provider_action_url     text        NOT NULL DEFAULT '',
    internal_transaction_id uuid        UNIQUE REFERENCES transactions (id),
    receipt_asset_id        uuid        REFERENCES payment_assets (id),
    status                  text        NOT NULL DEFAULT 'CREATED'
                                        CHECK (status IN ('CREATED', 'PENDING', 'PROCESSING', 'SUCCEEDED', 'FAILED', 'EXPIRED', 'CANCELLED')),
    failure_code            text        NOT NULL DEFAULT '',
    failure_reason          text        NOT NULL DEFAULT '',
    idempotency_key         text        NOT NULL DEFAULT '',
    trace_context           jsonb       NOT NULL DEFAULT '{}'::jsonb,
    created_at              timestamptz NOT NULL DEFAULT now(),
    updated_at              timestamptz NOT NULL DEFAULT now(),
    settled_at              timestamptz,
    FOREIGN KEY (merchant_wallet_id, currency) REFERENCES accounts (id, currency),
    FOREIGN KEY (payer_wallet_id, currency) REFERENCES accounts (id, currency),
    CHECK (payer_wallet_id IS NULL OR payer_wallet_id <> merchant_wallet_id),
    CHECK ((status = 'SUCCEEDED') = (internal_transaction_id IS NOT NULL)),
    CHECK ((status = 'SUCCEEDED') = (settled_at IS NOT NULL))
);

CREATE INDEX payments_merchant_created_idx
    ON payments (merchant_id, created_at DESC, id DESC);
CREATE INDEX payments_merchant_status_created_idx
    ON payments (merchant_id, status, created_at DESC);
CREATE INDEX payments_link_created_idx
    ON payments (payment_link_id, created_at DESC);
CREATE UNIQUE INDEX payments_session_succeeded_idx
    ON payments (checkout_session_id) WHERE status = 'SUCCEEDED';
CREATE UNIQUE INDEX payments_provider_ref_idx
    ON payments (provider, provider_reference) WHERE provider_reference <> '';
CREATE INDEX payments_open_idx
    ON payments (updated_at) WHERE status IN ('CREATED', 'PENDING', 'PROCESSING');

-- Append-only payment state transition audit trail.
CREATE TABLE payment_state_events (
    id         bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    payment_id uuid        NOT NULL REFERENCES payments (id),
    from_state text        NOT NULL DEFAULT '',
    to_state   text        NOT NULL,
    actor_type text        NOT NULL,
    actor_id   text        NOT NULL DEFAULT '',
    reason     text        NOT NULL DEFAULT '',
    metadata   jsonb       NOT NULL DEFAULT '{}'::jsonb,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX payment_state_events_payment_idx
    ON payment_state_events (payment_id, id);

-- Append-only log of outbound/verification attempts to external providers.
CREATE TABLE provider_attempts (
    id                 bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    payment_id         uuid        NOT NULL REFERENCES payments (id),
    provider           text        NOT NULL,
    operation          text        NOT NULL,
    attempt_number     integer     NOT NULL CHECK (attempt_number > 0),
    request_reference  text        NOT NULL DEFAULT '',
    response_reference text        NOT NULL DEFAULT '',
    status             text        NOT NULL CHECK (status IN ('succeeded', 'pending', 'failed', 'timeout')),
    error_code         text        NOT NULL DEFAULT '',
    error_message      text        NOT NULL DEFAULT '',
    latency_ms         integer     NOT NULL DEFAULT 0,
    created_at         timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX provider_attempts_payment_idx
    ON provider_attempts (payment_id, attempt_number, id);

-- Least-privilege grants for the runtime wallet_app role.
GRANT SELECT, INSERT, UPDATE, DELETE ON payment_links, checkout_sessions, payments TO wallet_app;
GRANT SELECT, INSERT ON payment_state_events, provider_attempts TO wallet_app;
REVOKE UPDATE, DELETE ON payment_state_events, provider_attempts FROM wallet_app;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO wallet_app;

COMMIT;
