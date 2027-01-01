BEGIN;

-- Milestone 7: Enterprise Approval Workflow, Maker-Checker Controls,
-- Multi-Tenant RBAC Memberships, Request Integrity Snapshots, and Standalone Payment Refunds.
-- Compatible with local Docker PostgreSQL 17 and Neon PostgreSQL 18.7 (`wallet_owner` -> `wallet_app`).

-- 1. Merchant Operational Status & Governance Controls.
CREATE TABLE merchant_controls (
    merchant_id    uuid        PRIMARY KEY,
    status         text        NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'suspended')),
    suspend_reason text        NOT NULL DEFAULT '',
    updated_by     uuid,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now()
);

-- 2. Merchant-Scoped RBAC Memberships & Live Revocable Permissions (No auto-grants).
CREATE TABLE merchant_memberships (
    id          uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    merchant_id uuid        NOT NULL,
    user_id     uuid        NOT NULL,
    role_name   text        NOT NULL CHECK (role_name IN (
        'merchant_owner',
        'finance_maker',
        'finance_checker',
        'finance_manager',
        'senior_approver',
        'compliance_reviewer',
        'platform_admin',
        'read_only_auditor'
    )),
    permissions text[]      NOT NULL DEFAULT '{}'::text[],
    status      text        NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'suspended', 'revoked')),
    granted_by  uuid        NOT NULL,
    revoked_by  uuid,
    revoked_at  timestamptz,
    version     bigint      NOT NULL DEFAULT 1 CHECK (version > 0),
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (merchant_id, user_id)
);

CREATE INDEX merchant_memberships_user_idx ON merchant_memberships (user_id, status);
CREATE INDEX merchant_memberships_merchant_idx ON merchant_memberships (merchant_id, status);

-- 3. Standalone Checkout Payment Refunds (integrates directly with payment_refund approvals & reconcile).
CREATE TABLE payment_refunds (
    id                    uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    payment_id            uuid        NOT NULL REFERENCES payments (id),
    merchant_id           uuid        NOT NULL,
    amount                bigint      NOT NULL CHECK (amount > 0),
    currency              text        NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    destination_type      text        NOT NULL CHECK (destination_type IN ('wallet', 'provider')),
    destination_wallet_id uuid        REFERENCES accounts (id),
    provider_code         text        NOT NULL DEFAULT '',
    provider_refund_ref   text        NOT NULL DEFAULT '',
    status                text        NOT NULL CHECK (status IN (
        'PENDING', 'PROCESSING', 'SUCCEEDED', 'FAILED', 'UNKNOWN', 'REQUIRES_RECONCILIATION'
    )),
    reserve_tx_id         uuid        REFERENCES transactions (id),
    settle_tx_id          uuid        REFERENCES transactions (id),
    approval_request_id   uuid,
    idempotency_key       text        NOT NULL,
    reason                text        NOT NULL DEFAULT '',
    actor_id              text        NOT NULL DEFAULT '',
    failure_code          text        NOT NULL DEFAULT '',
    failure_reason        text        NOT NULL DEFAULT '',
    created_at            timestamptz NOT NULL DEFAULT now(),
    updated_at            timestamptz NOT NULL DEFAULT now(),
    completed_at          timestamptz,
    UNIQUE (payment_id, idempotency_key)
);

CREATE UNIQUE INDEX payment_refunds_provider_ref_idx
    ON payment_refunds (provider_code, provider_refund_ref)
    WHERE provider_refund_ref <> '';
CREATE INDEX payment_refunds_payment_status_idx ON payment_refunds (payment_id, status);

-- Optional approval gate link on external payout instructions.
ALTER TABLE payout_instructions
    ADD COLUMN IF NOT EXISTS approval_request_id uuid;
CREATE INDEX IF NOT EXISTS payout_instructions_approval_idx
    ON payout_instructions (approval_request_id)
    WHERE approval_request_id IS NOT NULL;

-- 4. Approval Policies & Immutable Versioned Policy Definitions.
CREATE TABLE approval_policies (
    id              uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    merchant_id     uuid        NOT NULL,
    name            text        NOT NULL CHECK (char_length(name) BETWEEN 1 AND 120),
    description     text        NOT NULL DEFAULT '',
    operation_type  text        NOT NULL CHECK (operation_type IN (
        'escrow.release',
        'escrow.refund',
        'payout.initiate',
        'split_config.change',
        'payment.refund',
        'wallet.transfer',
        'subscription.plan_change',
        'subscription.cancel',
        'policy.activate'
    )),
    currency        text        NOT NULL CHECK (currency = '' OR currency ~ '^[A-Z]{3}$'),
    active          boolean     NOT NULL DEFAULT false,
    current_version integer     NOT NULL DEFAULT 1 CHECK (current_version > 0),
    active_version  integer     CHECK (active_version IS NULL OR active_version > 0),
    created_by      uuid        NOT NULL,
    updated_by      uuid,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX approval_policies_lookup_idx
    ON approval_policies (merchant_id, operation_type, currency, active);

-- Append-only immutable versions of approval policies (never modified after insert).
CREATE TABLE approval_policy_versions (
    id                            uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    policy_id                     uuid        NOT NULL REFERENCES approval_policies (id),
    merchant_id                   uuid        NOT NULL,
    version                       integer     NOT NULL CHECK (version > 0),
    operation_type                text        NOT NULL,
    currency                      text        NOT NULL CHECK (currency = '' OR currency ~ '^[A-Z]{3}$'),
    min_amount_minor              bigint      NOT NULL DEFAULT 0 CHECK (min_amount_minor >= 0),
    max_amount_minor              bigint      CHECK (max_amount_minor IS NULL OR max_amount_minor >= min_amount_minor),
    risk_levels                   text[]      NOT NULL DEFAULT '{}'::text[],
    priority                      integer     NOT NULL DEFAULT 100,
    stage_mode                    text        NOT NULL CHECK (stage_mode IN ('sequential', 'parallel')),
    require_maker_checker         boolean     NOT NULL DEFAULT true,
    allow_multi_slot_same_approver boolean    NOT NULL DEFAULT false,
    block_beneficiary_approver    boolean     NOT NULL DEFAULT true,
    block_policy_creator_approval boolean     NOT NULL DEFAULT true,
    require_activation_approval   boolean     NOT NULL DEFAULT false,
    allow_controlled_reevaluation boolean     NOT NULL DEFAULT false,
    approval_ttl_seconds          bigint      NOT NULL DEFAULT 86400 CHECK (approval_ttl_seconds >= 60),
    expiring_notice_seconds       bigint      NOT NULL DEFAULT 3600 CHECK (expiring_notice_seconds >= 0),
    escalation_after_seconds      bigint      NOT NULL DEFAULT 0 CHECK (escalation_after_seconds >= 0),
    escalation_role               text        NOT NULL DEFAULT '',
    effective_from                timestamptz NOT NULL DEFAULT now(),
    effective_until               timestamptz,
    created_by                    uuid        NOT NULL,
    change_reason                 text        NOT NULL DEFAULT '',
    created_at                    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (policy_id, version)
);

CREATE INDEX approval_policy_versions_effective_idx
    ON approval_policy_versions (merchant_id, operation_type, version DESC);

-- Append-only stage blueprints per policy version.
CREATE TABLE approval_policy_stages (
    id                   uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    policy_version_id    uuid        NOT NULL REFERENCES approval_policy_versions (id),
    stage_order          integer     NOT NULL CHECK (stage_order >= 1),
    name                 text        NOT NULL CHECK (name <> ''),
    allowed_roles        text[]      NOT NULL CHECK (cardinality(allowed_roles) > 0),
    required_permissions text[]      NOT NULL DEFAULT ARRAY['approval.request.approve']::text[],
    excluded_roles       text[]      NOT NULL DEFAULT '{}'::text[],
    min_approvals        integer     NOT NULL DEFAULT 1 CHECK (min_approvals >= 1),
    quorum_total         integer     NOT NULL DEFAULT 1 CHECK (quorum_total >= min_approvals),
    allow_self_approval  boolean     NOT NULL DEFAULT false,
    created_at           timestamptz NOT NULL DEFAULT now(),
    UNIQUE (policy_version_id, stage_order)
);

-- 5. Approval Requests & Strict Lifecycle State Machine.
CREATE TABLE approval_requests (
    id                   uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    merchant_id          uuid        NOT NULL,
    operation_type       text        NOT NULL,
    target_type          text        NOT NULL,
    target_id            uuid        NOT NULL,
    amount_minor         bigint      NOT NULL DEFAULT 0 CHECK (amount_minor >= 0),
    currency             text        NOT NULL CHECK (currency = '' OR currency ~ '^[A-Z]{3}$'),
    risk_level           text        NOT NULL DEFAULT 'normal',
    initiated_by         uuid        NOT NULL,
    policy_id            uuid        NOT NULL REFERENCES approval_policies (id),
    policy_version       integer     NOT NULL CHECK (policy_version > 0),
    policy_version_id    uuid        NOT NULL REFERENCES approval_policy_versions (id),
    stage_mode           text        NOT NULL CHECK (stage_mode IN ('sequential', 'parallel')),
    current_stage_order  integer     NOT NULL DEFAULT 1 CHECK (current_stage_order >= 1),
    total_stages         integer     NOT NULL CHECK (total_stages >= 1),
    request_digest       text        NOT NULL CHECK (length(request_digest) = 64),
    digest_hmac          text        NOT NULL CHECK (digest_hmac <> ''),
    status               text        NOT NULL CHECK (status IN (
        'DRAFT',
        'PENDING_APPROVAL',
        'IN_REVIEW',
        'APPROVED',
        'REJECTED',
        'EXPIRED',
        'CANCELLED',
        'EXECUTION_QUEUED',
        'EXECUTING',
        'EXECUTION_SUCCEEDED',
        'EXECUTION_FAILED',
        'EXECUTION_REQUIRES_REVIEW'
    )),
    idempotency_key      text        NOT NULL DEFAULT '',
    reason               text        NOT NULL DEFAULT '',
    rejection_reason     text        NOT NULL DEFAULT '',
    cancellation_reason  text        NOT NULL DEFAULT '',
    version              integer     NOT NULL DEFAULT 1 CHECK (version > 0),
    expires_at           timestamptz NOT NULL,
    expiring_notified_at timestamptz,
    escalate_at          timestamptz,
    escalated_at         timestamptz,
    escalated_to_role    text        NOT NULL DEFAULT '',
    approved_at          timestamptz,
    rejected_at          timestamptz,
    expired_at           timestamptz,
    cancelled_at         timestamptz,
    executed_at          timestamptz,
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX approval_requests_idemp_idx
    ON approval_requests (merchant_id, idempotency_key)
    WHERE idempotency_key <> '';
CREATE UNIQUE INDEX approval_requests_active_target_idx
    ON approval_requests (merchant_id, operation_type, target_id, request_digest)
    WHERE status IN ('PENDING_APPROVAL', 'IN_REVIEW', 'APPROVED', 'EXECUTION_QUEUED', 'EXECUTING');
CREATE INDEX approval_requests_merchant_status_idx
    ON approval_requests (merchant_id, status, created_at DESC, id DESC);
CREATE INDEX approval_requests_due_expiry_idx
    ON approval_requests (expires_at ASC)
    WHERE status IN ('PENDING_APPROVAL', 'IN_REVIEW');
CREATE INDEX approval_requests_due_escalate_idx
    ON approval_requests (escalate_at ASC)
    WHERE escalate_at IS NOT NULL AND escalated_at IS NULL AND status IN ('PENDING_APPROVAL', 'IN_REVIEW');

-- 6. Immutable Cryptographic Payload Snapshot per Approval Request.
CREATE TABLE approval_request_snapshots (
    approval_request_id uuid        PRIMARY KEY REFERENCES approval_requests (id),
    merchant_id         uuid        NOT NULL,
    initiated_by        uuid        NOT NULL,
    operation_type      text        NOT NULL,
    target_type         text        NOT NULL,
    target_id           uuid        NOT NULL,
    amount_minor        bigint      NOT NULL CHECK (amount_minor >= 0),
    currency            text        NOT NULL,
    recipient_ref       text        NOT NULL DEFAULT '',
    recipient_user_id   uuid,
    policy_id           uuid        NOT NULL,
    policy_version      integer     NOT NULL,
    canonical_params    jsonb       NOT NULL DEFAULT '{}'::jsonb,
    canonical_payload   text        NOT NULL,
    digest_sha256       text        NOT NULL CHECK (length(digest_sha256) = 64),
    digest_hmac         text        NOT NULL CHECK (digest_hmac <> ''),
    created_at          timestamptz NOT NULL DEFAULT now(),
    expires_at          timestamptz NOT NULL
);

-- 7. Instantiated Stages per Request (tracks quorum and activation).
CREATE TABLE approval_stages (
    id                   uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    approval_request_id  uuid        NOT NULL REFERENCES approval_requests (id),
    merchant_id          uuid        NOT NULL,
    stage_order          integer     NOT NULL CHECK (stage_order >= 1),
    name                 text        NOT NULL,
    allowed_roles        text[]      NOT NULL,
    required_permissions text[]      NOT NULL,
    excluded_roles       text[]      NOT NULL DEFAULT '{}'::text[],
    required_approvals   integer     NOT NULL CHECK (required_approvals >= 1),
    approved_count       integer     NOT NULL DEFAULT 0 CHECK (approved_count >= 0),
    allow_self_approval  boolean     NOT NULL DEFAULT false,
    escalated            boolean     NOT NULL DEFAULT false,
    status               text        NOT NULL CHECK (status IN (
        'PENDING', 'ACTIVE', 'COMPLETED', 'REJECTED', 'CANCELLED', 'EXPIRED'
    )),
    activated_at         timestamptz,
    completed_at         timestamptz,
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    UNIQUE (approval_request_id, stage_order)
);

CREATE INDEX approval_stages_req_active_idx
    ON approval_stages (approval_request_id, status, stage_order ASC);

-- 8. Immutable Individual Checker Decisions (strictly 1 vote per approver per stage).
CREATE TABLE approval_decisions (
    id                  uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    approval_request_id uuid        NOT NULL REFERENCES approval_requests (id),
    stage_id            uuid        NOT NULL REFERENCES approval_stages (id),
    merchant_id         uuid        NOT NULL,
    approver_id         uuid        NOT NULL,
    delegated_from      uuid,
    actor_role          text        NOT NULL,
    actor_permissions   text[]      NOT NULL DEFAULT '{}'::text[],
    decision            text        NOT NULL CHECK (decision IN (
        'APPROVE', 'REJECT', 'OVERRIDE_APPROVE', 'OVERRIDE_REJECT'
    )),
    reason              text        NOT NULL DEFAULT '',
    request_digest      text        NOT NULL CHECK (length(request_digest) = 64),
    idempotency_key     text        NOT NULL DEFAULT '',
    correlation_id      text        NOT NULL DEFAULT '',
    created_at          timestamptz NOT NULL DEFAULT now(),
    UNIQUE (stage_id, approver_id)
);

CREATE UNIQUE INDEX approval_decisions_idemp_idx
    ON approval_decisions (approval_request_id, idempotency_key)
    WHERE idempotency_key <> '';
CREATE INDEX approval_decisions_req_idx
    ON approval_decisions (approval_request_id, created_at ASC);

-- 9. Durable Execution Instructions & Leased Worker State.
CREATE TABLE approval_execution_records (
    id                   uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    approval_request_id  uuid        NOT NULL UNIQUE REFERENCES approval_requests (id),
    merchant_id          uuid        NOT NULL,
    operation_type       text        NOT NULL,
    target_type          text        NOT NULL,
    target_id            uuid        NOT NULL,
    idempotency_key      text        NOT NULL UNIQUE,
    request_digest       text        NOT NULL CHECK (length(request_digest) = 64),
    status               text        NOT NULL CHECK (status IN (
        'QUEUED', 'EXECUTING', 'SUCCEEDED', 'FAILED', 'REQUIRES_REVIEW', 'CANCELLED'
    )),
    attempt_count        integer     NOT NULL DEFAULT 0 CHECK (attempt_count >= 0),
    max_attempts         integer     NOT NULL DEFAULT 5 CHECK (max_attempts > 0),
    next_attempt_at      timestamptz NOT NULL DEFAULT now(),
    lease_owner          text        NOT NULL DEFAULT '',
    lease_expires_at     timestamptz,
    fencing_token        bigint      NOT NULL DEFAULT 0 CHECK (fencing_token >= 0),
    result_ref           text        NOT NULL DEFAULT '',
    execution_ledger_tx_id uuid      REFERENCES transactions (id),
    result_metadata      jsonb       NOT NULL DEFAULT '{}'::jsonb,
    failure_code         text        NOT NULL DEFAULT '',
    failure_reason       text        NOT NULL DEFAULT '',
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    completed_at         timestamptz
);

CREATE INDEX approval_execution_due_idx
    ON approval_execution_records (next_attempt_at ASC)
    WHERE status IN ('QUEUED', 'FAILED') AND attempt_count < max_attempts;
CREATE INDEX approval_execution_stale_lease_idx
    ON approval_execution_records (lease_expires_at ASC)
    WHERE status = 'EXECUTING' AND lease_expires_at IS NOT NULL;

-- 10. Optional Time-Limited Approval Delegations (cannot bypass maker-checker).
CREATE TABLE approval_delegations (
    id              uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    merchant_id     uuid        NOT NULL,
    delegator_id    uuid        NOT NULL,
    delegate_id     uuid        NOT NULL,
    operation_types text[]      NOT NULL DEFAULT '{}'::text[],
    status          text        NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'revoked', 'expired')),
    starts_at       timestamptz NOT NULL DEFAULT now(),
    expires_at      timestamptz NOT NULL,
    revoked_by      uuid,
    revoked_at      timestamptz,
    reason          text        NOT NULL DEFAULT '',
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    CHECK (delegator_id <> delegate_id AND expires_at > starts_at)
);

CREATE INDEX approval_delegations_lookup_idx
    ON approval_delegations (merchant_id, delegate_id, status, expires_at);

-- 11. Append-Only Approval Audit Events.
CREATE TABLE approval_audit_events (
    id                  bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    approval_request_id uuid        REFERENCES approval_requests (id),
    merchant_id         uuid        NOT NULL,
    actor_id            text        NOT NULL,
    actor_role          text        NOT NULL DEFAULT '',
    actor_permissions   text[]      NOT NULL DEFAULT '{}'::text[],
    event_type          text        NOT NULL CHECK (event_type <> ''),
    from_state          text        NOT NULL DEFAULT '',
    to_state            text        NOT NULL DEFAULT '',
    decision            text        NOT NULL DEFAULT '',
    policy_id           uuid,
    policy_version      integer,
    request_digest      text        NOT NULL DEFAULT '',
    execution_ref       text        NOT NULL DEFAULT '',
    reason              text        NOT NULL DEFAULT '',
    correlation_id      text        NOT NULL DEFAULT '',
    metadata            jsonb       NOT NULL DEFAULT '{}'::jsonb,
    created_at          timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX approval_audit_events_req_idx
    ON approval_audit_events (approval_request_id, id ASC);
CREATE INDEX approval_audit_events_merchant_idx
    ON approval_audit_events (merchant_id, id DESC);

-- 12. Least-Privilege Runtime Permissions for wallet_app (compatible with local PG & Neon).
GRANT SELECT, INSERT, UPDATE ON
    merchant_controls,
    merchant_memberships,
    payment_refunds,
    approval_policies,
    approval_requests,
    approval_stages,
    approval_execution_records,
    approval_delegations
    TO wallet_app;

GRANT SELECT, INSERT ON
    approval_policy_versions,
    approval_policy_stages,
    approval_request_snapshots,
    approval_decisions,
    approval_audit_events
    TO wallet_app;

REVOKE UPDATE, DELETE ON
    approval_policy_versions,
    approval_policy_stages,
    approval_request_snapshots,
    approval_decisions,
    approval_audit_events
    FROM wallet_app;

GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO wallet_app;

COMMIT;
