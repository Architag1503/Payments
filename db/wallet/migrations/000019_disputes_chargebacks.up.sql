BEGIN;

-- Milestone 8: Disputes, Card-Network Chargebacks, Private Evidence Versioning,
-- Submission Workflows, Deadlines, Provider Events, Financial Adjustments & Reconciliation.
-- Compatible with local Docker PostgreSQL 17 and Neon PostgreSQL 18.7 (`wallet_owner` -> `wallet_app`).

-- 1. Dispute & Chargeback System Ledger Accounts across supported currencies.
INSERT INTO accounts (kind, name, currency, normal_balance) VALUES
    ('system', 'dispute_withheld',    'EUR', 'credit'),
    ('system', 'dispute_withheld',    'GBP', 'credit'),
    ('system', 'dispute_withheld',    'INR', 'credit'),
    ('system', 'dispute_withheld',    'JPY', 'credit'),
    ('system', 'dispute_withheld',    'USD', 'credit'),
    ('system', 'chargeback_loss',     'EUR', 'credit'),
    ('system', 'chargeback_loss',     'GBP', 'credit'),
    ('system', 'chargeback_loss',     'INR', 'credit'),
    ('system', 'chargeback_loss',     'JPY', 'credit'),
    ('system', 'chargeback_loss',     'USD', 'credit'),
    ('system', 'dispute_fee_expense', 'EUR', 'credit'),
    ('system', 'dispute_fee_expense', 'GBP', 'credit'),
    ('system', 'dispute_fee_expense', 'INR', 'credit'),
    ('system', 'dispute_fee_expense', 'JPY', 'credit'),
    ('system', 'dispute_fee_expense', 'USD', 'credit'),
    ('system', 'dispute_recovered',   'EUR', 'debit'),
    ('system', 'dispute_recovered',   'GBP', 'debit'),
    ('system', 'dispute_recovered',   'INR', 'debit'),
    ('system', 'dispute_recovered',   'JPY', 'debit'),
    ('system', 'dispute_recovered',   'USD', 'debit')
ON CONFLICT (name, currency) WHERE kind = 'system' DO NOTHING;

-- 2. Extend Providers Table with Explicit Dispute Capability Flags (Never assumed supported).
ALTER TABLE providers
    ADD COLUMN IF NOT EXISTS supports_dispute_notifications      boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS supports_dispute_retrieval          boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS supports_dispute_status_lookup      boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS supports_evidence_submission        boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS supports_evidence_file_uploads      boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS supports_evidence_submission_updates boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS supports_dispute_withdrawal         boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS supports_dispute_outcome_events     boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS supports_dispute_fee_info           boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS supports_dispute_reconciliation     boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS allows_late_evidence_submission     boolean NOT NULL DEFAULT false;

UPDATE providers
SET supports_dispute_notifications      = true,
    supports_dispute_retrieval          = true,
    supports_dispute_status_lookup      = true,
    supports_evidence_submission        = true,
    supports_evidence_file_uploads      = true,
    supports_evidence_submission_updates = true,
    supports_dispute_withdrawal         = true,
    supports_dispute_outcome_events     = true,
    supports_dispute_fee_info           = true,
    supports_dispute_reconciliation     = true,
    allows_late_evidence_submission     = false,
    capability_version = capability_version + 1,
    updated_at = now()
WHERE provider_code IN ('sandbox', 'sandbox_a');

UPDATE providers
SET supports_dispute_notifications      = true,
    supports_dispute_retrieval          = true,
    supports_dispute_status_lookup      = true,
    supports_evidence_submission        = true,
    supports_evidence_file_uploads      = false,
    supports_evidence_submission_updates = false,
    supports_dispute_withdrawal         = false,
    supports_dispute_outcome_events     = true,
    supports_dispute_fee_info           = true,
    supports_dispute_reconciliation     = true,
    allows_late_evidence_submission     = false,
    capability_version = capability_version + 1,
    updated_at = now()
WHERE provider_code = 'sandbox_b';

UPDATE providers
SET supports_dispute_notifications      = true,
    supports_dispute_retrieval          = false,
    supports_dispute_status_lookup      = false,
    supports_evidence_submission        = false,
    supports_evidence_file_uploads      = false,
    supports_evidence_submission_updates = false,
    supports_dispute_withdrawal         = false,
    supports_dispute_outcome_events     = false,
    supports_dispute_fee_info           = false,
    supports_dispute_reconciliation     = false,
    allows_late_evidence_submission     = false,
    capability_version = capability_version + 1,
    updated_at = now()
WHERE provider_code = 'sandbox_c';

-- 3. Extend Milestone 7 Approval Policy Operation Types to Include Sensitive Dispute Actions.
DO $$
DECLARE
    cname text;
BEGIN
    FOR cname IN
        SELECT conname
        FROM pg_constraint
        WHERE conrelid = 'approval_policies'::regclass
          AND contype = 'c'
          AND pg_get_constraintdef(oid) LIKE '%operation_type%'
    LOOP
        EXECUTE format('ALTER TABLE approval_policies DROP CONSTRAINT %I', cname);
    END LOOP;
END $$;

ALTER TABLE approval_policies
    ADD CONSTRAINT approval_policies_operation_type_check CHECK (operation_type IN (
        'escrow.release',
        'escrow.refund',
        'payout.initiate',
        'split_config.change',
        'payment.refund',
        'wallet.transfer',
        'subscription.plan_change',
        'subscription.cancel',
        'policy.activate',
        'dispute.submit_evidence',
        'dispute.withdraw',
        'dispute.financial_adjustment',
        'dispute.discretionary_refund'
    ));

-- 4. Dispute Reason Code Classification & Provider-to-Normalized Mapping.
CREATE TABLE dispute_reason_mappings (
    id                   uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    provider_code        text        NOT NULL DEFAULT '',
    provider_reason_code text        NOT NULL CHECK (provider_reason_code <> ''),
    normalized_category  text        NOT NULL CHECK (normalized_category IN (
        'unauthorized_transaction',
        'fraudulent_transaction',
        'duplicate_transaction',
        'transaction_not_recognized',
        'product_not_received',
        'product_not_as_described',
        'incorrect_amount',
        'credit_not_processed',
        'cancelled_recurring',
        'subscription_billing_dispute',
        'processing_error',
        'other'
    )),
    default_priority     text        NOT NULL DEFAULT 'normal' CHECK (default_priority IN ('low', 'normal', 'high', 'critical')),
    default_severity     text        NOT NULL DEFAULT 'medium' CHECK (default_severity IN ('low', 'medium', 'high', 'critical')),
    description          text        NOT NULL DEFAULT '',
    active               boolean     NOT NULL DEFAULT true,
    metadata             jsonb       NOT NULL DEFAULT '{}'::jsonb,
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    UNIQUE (provider_code, provider_reason_code)
);

-- Seed sandbox/internal reason mappings (explicitly non-proprietary / sandbox simulation codes).
INSERT INTO dispute_reason_mappings (
    provider_code, provider_reason_code, normalized_category, default_priority, default_severity, description, metadata
) VALUES
    ('sandbox',   'sandbox_fraud',             'fraudulent_transaction',      'critical', 'critical', 'Sandbox simulated fraudulent card/payment claim', '{"simulated": true}'::jsonb),
    ('sandbox',   'sandbox_unauthorized',      'unauthorized_transaction',    'high',     'high',     'Sandbox simulated unauthorized transaction claim', '{"simulated": true}'::jsonb),
    ('sandbox',   'sandbox_duplicate',         'duplicate_transaction',       'normal',   'medium',   'Sandbox simulated duplicate processing claim', '{"simulated": true}'::jsonb),
    ('sandbox',   'sandbox_unrecognized',      'transaction_not_recognized',  'normal',   'medium',   'Sandbox simulated unrecognized transaction claim', '{"simulated": true}'::jsonb),
    ('sandbox',   'sandbox_not_received',      'product_not_received',        'normal',   'medium',   'Sandbox simulated product/service not received', '{"simulated": true}'::jsonb),
    ('sandbox',   'sandbox_not_as_described',  'product_not_as_described',    'normal',   'medium',   'Sandbox simulated defective/not-as-described claim', '{"simulated": true}'::jsonb),
    ('sandbox',   'sandbox_incorrect_amount',  'incorrect_amount',            'normal',   'medium',   'Sandbox simulated amount mismatch claim', '{"simulated": true}'::jsonb),
    ('sandbox',   'sandbox_credit_pending',    'credit_not_processed',        'high',     'medium',   'Sandbox simulated uncredited refund claim', '{"simulated": true}'::jsonb),
    ('sandbox',   'sandbox_recurring_cancel',  'cancelled_recurring',         'normal',   'medium',   'Sandbox simulated cancelled subscription billing', '{"simulated": true}'::jsonb),
    ('sandbox',   'sandbox_sub_dispute',       'subscription_billing_dispute','normal',   'medium',   'Sandbox simulated subscription billing dispute', '{"simulated": true}'::jsonb),
    ('sandbox',   'sandbox_processing_error',  'processing_error',            'high',     'high',     'Sandbox simulated technical processing error', '{"simulated": true}'::jsonb),
    ('sandbox_a', 'sandbox_fraud',             'fraudulent_transaction',      'critical', 'critical', 'Sandbox A simulated fraudulent chargeback', '{"simulated": true}'::jsonb),
    ('sandbox_a', 'sandbox_not_received',      'product_not_received',        'normal',   'medium',   'Sandbox A simulated item not received', '{"simulated": true}'::jsonb),
    ('sandbox_b', 'sandbox_fraud',             'fraudulent_transaction',      'critical', 'critical', 'Sandbox B simulated fraudulent dispute', '{"simulated": true}'::jsonb),
    ('',          'general_dispute',           'other',                       'low',      'low',      'Fallback internal classification code', '{"simulated": false}'::jsonb)
ON CONFLICT (provider_code, provider_reason_code) DO NOTHING;

-- 5. Core Disputes Table.
CREATE TABLE disputes (
    id                      uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    merchant_id             uuid        NOT NULL,
    customer_id             uuid,
    dispute_category        text        NOT NULL CHECK (dispute_category IN (
        'internal_dispute', 'provider_dispute', 'card_chargeback'
    )),
    status                  text        NOT NULL CHECK (status IN (
        'OPEN',
        'UNDER_REVIEW',
        'NEEDS_INFORMATION',
        'EVIDENCE_REQUIRED',
        'EVIDENCE_IN_PROGRESS',
        'READY_FOR_SUBMISSION',
        'SUBMISSION_PENDING',
        'SUBMITTED',
        'PROVIDER_REVIEW',
        'CUSTOMER_RESPONSE_PENDING',
        'MERCHANT_RESPONSE_PENDING',
        'WON',
        'LOST',
        'PARTIALLY_WON',
        'WITHDRAWN',
        'CLOSED',
        'EXPIRED',
        'REQUIRES_RECONCILIATION'
    )),
    outcome                 text        NOT NULL DEFAULT '' CHECK (outcome IN (
        '',
        'WON',
        'LOST',
        'PARTIALLY_WON',
        'WITHDRAWN',
        'REFUNDED',
        'RESOLVED_INTERNALLY',
        'CLOSED_WITHOUT_FINANCIAL_ADJUSTMENT'
    )),
    outcome_source          text        NOT NULL DEFAULT '' CHECK (outcome_source IN (
        '', 'internal_review', 'provider_api', 'provider_webhook', 'reconciliation'
    )),
    financial_status        text        NOT NULL DEFAULT 'NONE' CHECK (financial_status IN (
        'NONE',
        'WITHHELD',
        'FEE_CHARGED',
        'LOSS_SETTLED',
        'RETURN_PENDING',
        'RETURNED',
        'REFUNDED',
        'REVERSED',
        'REQUIRES_RECONCILIATION'
    )),
    normalized_reason       text        NOT NULL CHECK (normalized_reason IN (
        'unauthorized_transaction',
        'fraudulent_transaction',
        'duplicate_transaction',
        'transaction_not_recognized',
        'product_not_received',
        'product_not_as_described',
        'incorrect_amount',
        'credit_not_processed',
        'cancelled_recurring',
        'subscription_billing_dispute',
        'processing_error',
        'other'
    )),
    provider_code           text        NOT NULL DEFAULT '',
    provider_dispute_ref    text        NOT NULL DEFAULT '',
    provider_reason_code    text        NOT NULL DEFAULT '',
    provider_reason_desc    text        NOT NULL DEFAULT '',
    network                 text        NOT NULL DEFAULT '',
    priority                text        NOT NULL DEFAULT 'normal' CHECK (priority IN ('low', 'normal', 'high', 'critical')),
    severity                text        NOT NULL DEFAULT 'medium' CHECK (severity IN ('low', 'medium', 'high', 'critical')),
    amount                  bigint      NOT NULL CHECK (amount > 0),
    won_amount              bigint      NOT NULL DEFAULT 0 CHECK (won_amount >= 0),
    lost_amount             bigint      NOT NULL DEFAULT 0 CHECK (lost_amount >= 0),
    fee_amount              bigint      NOT NULL DEFAULT 0 CHECK (fee_amount >= 0),
    currency                text        NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    payment_id              uuid        REFERENCES payments (id),
    refund_id               uuid        REFERENCES payment_refunds (id),
    payment_link_id         uuid        REFERENCES payment_links (id),
    checkout_session_id     uuid        REFERENCES checkout_sessions (id),
    subscription_id         uuid        REFERENCES subscriptions (id),
    invoice_id              uuid        REFERENCES invoices (id),
    billing_cycle_id        uuid        REFERENCES billing_cycles (id),
    escrow_id               uuid        REFERENCES escrow_arrangements (id),
    escrow_release_id       uuid        REFERENCES escrow_releases (id),
    escrow_refund_id        uuid        REFERENCES escrow_refunds (id),
    split_allocation_id     uuid        REFERENCES split_allocations (id),
    payout_id               uuid        REFERENCES payout_instructions (id),
    assigned_to             uuid,
    assigned_at             timestamptz,
    primary_deadline_at     timestamptz,
    primary_deadline_source text        NOT NULL DEFAULT '',
    transaction_snapshot    jsonb       NOT NULL DEFAULT '{}'::jsonb,
    provider_metadata       jsonb       NOT NULL DEFAULT '{}'::jsonb,
    resolution_reason       text        NOT NULL DEFAULT '',
    resolution_ref          text        NOT NULL DEFAULT '',
    resolved_at             timestamptz,
    closed_at               timestamptz,
    version                 bigint      NOT NULL DEFAULT 1 CHECK (version > 0),
    idempotency_key         text        NOT NULL DEFAULT '',
    created_by              text        NOT NULL DEFAULT '',
    correlation_id          text        NOT NULL DEFAULT '',
    created_at              timestamptz NOT NULL DEFAULT now(),
    updated_at              timestamptz NOT NULL DEFAULT now(),
    CHECK (won_amount <= amount AND lost_amount <= amount)
);

CREATE UNIQUE INDEX disputes_provider_ref_uq
    ON disputes (provider_code, provider_dispute_ref)
    WHERE provider_dispute_ref <> '';

CREATE UNIQUE INDEX disputes_merchant_idem_uq
    ON disputes (merchant_id, idempotency_key)
    WHERE idempotency_key <> '';

CREATE INDEX disputes_merchant_status_created_idx
    ON disputes (merchant_id, status, created_at DESC, id DESC);
CREATE INDEX disputes_merchant_reason_idx
    ON disputes (merchant_id, normalized_reason, created_at DESC);
CREATE INDEX disputes_payment_idx
    ON disputes (payment_id, created_at DESC) WHERE payment_id IS NOT NULL;
CREATE INDEX disputes_escrow_idx
    ON disputes (escrow_id) WHERE escrow_id IS NOT NULL;
CREATE INDEX disputes_deadline_active_idx
    ON disputes (primary_deadline_at, id)
    WHERE primary_deadline_at IS NOT NULL AND status NOT IN ('CLOSED', 'EXPIRED', 'WITHDRAWN');

-- 6. Immutable Normalized Dispute References & Snapshots.
CREATE TABLE dispute_references (
    id          uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    dispute_id  uuid        NOT NULL REFERENCES disputes (id),
    merchant_id uuid        NOT NULL,
    entity_type text        NOT NULL CHECK (entity_type IN (
        'payment', 'refund', 'payment_link', 'checkout_session', 'subscription',
        'invoice', 'billing_cycle', 'escrow', 'escrow_release', 'escrow_refund',
        'split_allocation', 'payout'
    )),
    entity_id   uuid        NOT NULL,
    snapshot    jsonb       NOT NULL DEFAULT '{}'::jsonb,
    created_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (dispute_id, entity_type, entity_id)
);

CREATE INDEX dispute_references_entity_idx ON dispute_references (entity_type, entity_id);

-- 7. Append-Only Dispute Timeline & Audit History.
CREATE TABLE dispute_history (
    id             bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    dispute_id     uuid        NOT NULL REFERENCES disputes (id),
    merchant_id    uuid        NOT NULL,
    event_type     text        NOT NULL CHECK (event_type <> ''),
    from_status    text        NOT NULL DEFAULT '',
    to_status      text        NOT NULL DEFAULT '',
    actor_type     text        NOT NULL CHECK (actor_type <> ''),
    actor_id       text        NOT NULL DEFAULT '',
    actor_role     text        NOT NULL DEFAULT '',
    reason         text        NOT NULL DEFAULT '',
    metadata       jsonb       NOT NULL DEFAULT '{}'::jsonb,
    correlation_id text        NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX dispute_history_dispute_idx ON dispute_history (dispute_id, id ASC);
CREATE INDEX dispute_history_merchant_idx ON dispute_history (merchant_id, id DESC);

-- 8. Reviewer Assignments.
CREATE TABLE dispute_assignments (
    id            uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    dispute_id    uuid        NOT NULL REFERENCES disputes (id),
    merchant_id   uuid        NOT NULL,
    assignee_id   uuid        NOT NULL,
    assigned_by   uuid        NOT NULL,
    active        boolean     NOT NULL DEFAULT true,
    reason        text        NOT NULL DEFAULT '',
    created_at    timestamptz NOT NULL DEFAULT now(),
    unassigned_at timestamptz
);

CREATE UNIQUE INDEX dispute_assignments_active_uq
    ON dispute_assignments (dispute_id)
    WHERE active = true;
CREATE INDEX dispute_assignments_assignee_idx
    ON dispute_assignments (merchant_id, assignee_id, active);

-- 9. Private Dispute Evidence Metadata, Append-Only Versions, and Access Audit Log.
CREATE TABLE dispute_evidence (
    id               uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    dispute_id       uuid        NOT NULL REFERENCES disputes (id),
    merchant_id      uuid        NOT NULL,
    evidence_category text       NOT NULL CHECK (evidence_category IN (
        'invoice_receipt',
        'order_confirmation',
        'delivery_confirmation',
        'tracking_info',
        'customer_communication',
        'refund_confirmation',
        'cancellation_confirmation',
        'terms_and_conditions',
        'service_fulfillment',
        'subscription_authorization',
        'transaction_document',
        'other'
    )),
    current_version  integer     NOT NULL DEFAULT 1 CHECK (current_version > 0),
    locked           boolean     NOT NULL DEFAULT false,
    review_status    text        NOT NULL DEFAULT 'pending_review' CHECK (review_status IN (
        'pending_review', 'approved', 'rejected', 'submitted'
    )),
    reviewed_by      uuid,
    reviewed_at      timestamptz,
    review_notes     text        NOT NULL DEFAULT '',
    status           text        NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'deleted')),
    deleted_at       timestamptz,
    created_by       text        NOT NULL,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX dispute_evidence_dispute_idx ON dispute_evidence (dispute_id, created_at ASC);

CREATE TABLE dispute_evidence_versions (
    id                  uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    evidence_id         uuid        NOT NULL REFERENCES dispute_evidence (id),
    dispute_id          uuid        NOT NULL REFERENCES disputes (id),
    merchant_id         uuid        NOT NULL,
    version             integer     NOT NULL CHECK (version > 0),
    original_filename   text        NOT NULL CHECK (original_filename <> ''),
    media_type          text        NOT NULL CHECK (media_type <> ''),
    file_size           bigint      NOT NULL CHECK (file_size > 0),
    storage_bucket      text        NOT NULL CHECK (storage_bucket <> ''),
    storage_key         text        NOT NULL CHECK (storage_key <> ''),
    content_sha256      text        NOT NULL CHECK (content_sha256 ~ '^[0-9a-f]{64}$'),
    malware_scan_status text        NOT NULL DEFAULT 'skipped_unavailable' CHECK (malware_scan_status IN (
        'clean', 'infected', 'pending', 'skipped_unavailable', 'scan_error'
    )),
    malware_scan_engine text        NOT NULL DEFAULT '',
    uploaded_by         text        NOT NULL,
    metadata            jsonb       NOT NULL DEFAULT '{}'::jsonb,
    created_at          timestamptz NOT NULL DEFAULT now(),
    UNIQUE (evidence_id, version)
);

CREATE INDEX dispute_evidence_versions_dispute_idx
    ON dispute_evidence_versions (dispute_id, evidence_id, version DESC);

CREATE TABLE dispute_evidence_access_log (
    id                  bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    evidence_id         uuid        NOT NULL REFERENCES dispute_evidence (id),
    evidence_version_id uuid        NOT NULL REFERENCES dispute_evidence_versions (id),
    dispute_id          uuid        NOT NULL REFERENCES disputes (id),
    merchant_id         uuid        NOT NULL,
    actor_id            text        NOT NULL,
    actor_role          text        NOT NULL DEFAULT '',
    action              text        NOT NULL CHECK (action IN ('upload', 'replace', 'view_metadata', 'presign_download', 'download', 'delete_request', 'provider_submit')),
    reason              text        NOT NULL DEFAULT '',
    correlation_id      text        NOT NULL DEFAULT '',
    created_at          timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX dispute_evidence_access_log_ev_idx ON dispute_evidence_access_log (evidence_id, id DESC);

-- 10. Versioned Immutable Submission Packages & Fenced Leased Submissions.
CREATE TABLE dispute_submission_packages (
    id                   uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    dispute_id           uuid        NOT NULL REFERENCES disputes (id),
    merchant_id          uuid        NOT NULL,
    package_version      integer     NOT NULL CHECK (package_version > 0),
    manifest             jsonb       NOT NULL,
    manifest_sha256      text        NOT NULL CHECK (manifest_sha256 ~ '^[0-9a-f]{64}$'),
    evidence_version_ids uuid[]      NOT NULL,
    summary_statement    text        NOT NULL DEFAULT '',
    status               text        NOT NULL CHECK (status IN (
        'DRAFT', 'READY', 'PENDING_APPROVAL', 'SUBMITTING', 'SUBMITTED', 'FAILED', 'SUPERSEDED'
    )),
    approval_request_id  uuid,
    locked               boolean     NOT NULL DEFAULT false,
    version              bigint      NOT NULL DEFAULT 1 CHECK (version > 0),
    created_by           text        NOT NULL,
    submitted_at         timestamptz,
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    UNIQUE (dispute_id, package_version)
);

CREATE TABLE dispute_submissions (
    id                      uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    dispute_id              uuid        NOT NULL REFERENCES disputes (id),
    package_id              uuid        NOT NULL REFERENCES dispute_submission_packages (id),
    merchant_id             uuid        NOT NULL,
    provider_code           text        NOT NULL CHECK (provider_code <> ''),
    idempotency_key         text        NOT NULL CHECK (idempotency_key <> ''),
    status                  text        NOT NULL CHECK (status IN (
        'QUEUED', 'SUBMITTING', 'SUBMITTED', 'FAILED', 'UNKNOWN', 'REQUIRES_RECONCILIATION'
    )),
    provider_submission_ref text        NOT NULL DEFAULT '',
    attempt_count           integer     NOT NULL DEFAULT 0 CHECK (attempt_count >= 0),
    max_attempts            integer     NOT NULL DEFAULT 5 CHECK (max_attempts > 0),
    next_attempt_at         timestamptz NOT NULL DEFAULT now(),
    lease_owner             text        NOT NULL DEFAULT '',
    lease_expires_at        timestamptz,
    fencing_token           bigint      NOT NULL DEFAULT 0 CHECK (fencing_token >= 0),
    error_code              text        NOT NULL DEFAULT '',
    error_message           text        NOT NULL DEFAULT '',
    response_metadata       jsonb       NOT NULL DEFAULT '{}'::jsonb,
    approval_request_id     uuid,
    submitted_at            timestamptz,
    created_by              text        NOT NULL,
    created_at              timestamptz NOT NULL DEFAULT now(),
    updated_at              timestamptz NOT NULL DEFAULT now(),
    UNIQUE (idempotency_key),
    UNIQUE (package_id)
);

CREATE INDEX dispute_submissions_due_idx
    ON dispute_submissions (next_attempt_at, id)
    WHERE status IN ('QUEUED', 'FAILED', 'UNKNOWN');
CREATE INDEX dispute_submissions_lease_idx
    ON dispute_submissions (lease_expires_at, id)
    WHERE status = 'SUBMITTING';

-- 11. Durable Dispute Deadlines.
CREATE TABLE dispute_deadlines (
    id                   uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    dispute_id           uuid        NOT NULL REFERENCES disputes (id),
    merchant_id          uuid        NOT NULL,
    deadline_type        text        NOT NULL CHECK (deadline_type IN (
        'merchant_evidence', 'additional_info', 'provider_response', 'internal_review', 'internal_escalation'
    )),
    source               text        NOT NULL CHECK (source IN (
        'provider_api', 'provider_webhook', 'merchant_policy', 'platform_policy', 'manual_override'
    )),
    due_at               timestamptz NOT NULL,
    source_timezone      text        NOT NULL DEFAULT 'UTC',
    warning_lead_minutes integer     NOT NULL DEFAULT 1440 CHECK (warning_lead_minutes >= 0),
    warning_sent_at      timestamptz,
    escalated_at         timestamptz,
    expired_at           timestamptz,
    status               text        NOT NULL DEFAULT 'ACTIVE' CHECK (status IN (
        'ACTIVE', 'WARNING_SENT', 'ESCALATED', 'SATISFIED', 'EXPIRED', 'SUPERSEDED', 'WAIVED'
    )),
    superseded_by        uuid        REFERENCES dispute_deadlines (id),
    lease_owner          text        NOT NULL DEFAULT '' ,
    lease_expires_at     timestamptz,
    metadata             jsonb       NOT NULL DEFAULT '{}'::jsonb,
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX dispute_deadlines_due_idx
    ON dispute_deadlines (due_at, id)
    WHERE status IN ('ACTIVE', 'WARNING_SENT', 'ESCALATED');
CREATE INDEX dispute_deadlines_dispute_idx
    ON dispute_deadlines (dispute_id, status, due_at ASC);

-- 12. Provider Event Deduplication & Out-of-Order Ordering Log.
CREATE TABLE dispute_provider_events (
    id                   uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    dispute_id           uuid        REFERENCES disputes (id),
    provider_code        text        NOT NULL CHECK (provider_code <> ''),
    provider_event_id    text        NOT NULL CHECK (provider_event_id <> ''),
    provider_dispute_ref text        NOT NULL CHECK (provider_dispute_ref <> ''),
    provider_payment_ref text        NOT NULL DEFAULT '',
    event_type           text        NOT NULL CHECK (event_type <> ''),
    normalized_status    text        NOT NULL DEFAULT '',
    occurred_at          timestamptz NOT NULL,
    processed_status     text        NOT NULL DEFAULT 'RECEIVED' CHECK (processed_status IN (
        'RECEIVED', 'APPLIED', 'IGNORED_OUT_OF_ORDER', 'REQUIRES_RECONCILIATION', 'FAILED'
    )),
    payload              jsonb       NOT NULL DEFAULT '{}'::jsonb,
    error_message        text        NOT NULL DEFAULT '',
    created_at           timestamptz NOT NULL DEFAULT now(),
    UNIQUE (provider_code, provider_event_id)
);

CREATE INDEX dispute_provider_events_ref_idx
    ON dispute_provider_events (provider_code, provider_dispute_ref, created_at DESC);

-- 13. Financial Impact & Ledger Adjustment Records (Never mutate ledger directly).
CREATE TABLE dispute_financial_adjustments (
    id                      uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    dispute_id              uuid        NOT NULL REFERENCES disputes (id),
    merchant_id             uuid        NOT NULL,
    adjustment_type         text        NOT NULL CHECK (adjustment_type IN (
        'WITHHOLD', 'WON_RETURN', 'LOSS_DEBIT', 'DISPUTE_FEE', 'REFUND', 'COMPENSATING_REVERSAL'
    )),
    status                  text        NOT NULL CHECK (status IN (
        'PENDING', 'PENDING_APPROVAL', 'POSTED', 'REQUIRES_RECONCILIATION', 'REVERSED', 'FAILED'
    )),
    source                  text        NOT NULL CHECK (source IN (
        'provider_webhook', 'provider_api', 'reconciliation', 'internal_workflow', 'approval_execution'
    )),
    amount                  bigint      NOT NULL CHECK (amount > 0),
    currency                text        NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    uses_withheld           boolean     NOT NULL DEFAULT false,
    ledger_tx_id            uuid        REFERENCES transactions (id),
    refund_id               uuid        REFERENCES payment_refunds (id),
    reverses_adjustment_id  uuid        REFERENCES dispute_financial_adjustments (id),
    approval_request_id     uuid,
    provider_adjustment_ref text        NOT NULL DEFAULT '',
    idempotency_key         text        NOT NULL CHECK (idempotency_key <> ''),
    failure_code            text        NOT NULL DEFAULT '',
    failure_reason          text        NOT NULL DEFAULT '',
    actor_id                text        NOT NULL DEFAULT '',
    metadata                jsonb       NOT NULL DEFAULT '{}'::jsonb,
    created_at              timestamptz NOT NULL DEFAULT now(),
    updated_at              timestamptz NOT NULL DEFAULT now(),
    UNIQUE (idempotency_key),
    CHECK (status <> 'POSTED' OR ledger_tx_id IS NOT NULL OR refund_id IS NOT NULL)
);

CREATE UNIQUE INDEX dispute_fin_adj_provider_ref_uq
    ON dispute_financial_adjustments (dispute_id, adjustment_type, provider_adjustment_ref)
    WHERE provider_adjustment_ref <> '';
CREATE INDEX dispute_fin_adj_dispute_idx
    ON dispute_financial_adjustments (dispute_id, created_at ASC);

-- 14. Append-Only Internal Investigation Notes.
CREATE TABLE dispute_notes (
    id          uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    dispute_id  uuid        NOT NULL REFERENCES disputes (id),
    merchant_id uuid        NOT NULL,
    author_id   text        NOT NULL,
    author_role text        NOT NULL DEFAULT '',
    visibility  text        NOT NULL DEFAULT 'internal_only' CHECK (visibility IN ('internal_only', 'merchant_visible')),
    body        text        NOT NULL CHECK (length(trim(body)) > 0),
    created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX dispute_notes_dispute_idx ON dispute_notes (dispute_id, created_at ASC);

-- 15. Provider-vs-Internal Dispute Reconciliation Records & Mismatch Exceptions.
CREATE TABLE dispute_reconciliation_records (
    id                   uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    dispute_id           uuid        REFERENCES disputes (id),
    merchant_id          uuid,
    provider_code        text        NOT NULL CHECK (provider_code <> ''),
    provider_dispute_ref text        NOT NULL DEFAULT '',
    mismatch_type        text        NOT NULL CHECK (mismatch_type IN (
        'status_mismatch',
        'missing_internal_dispute',
        'missing_provider_event',
        'submission_mismatch',
        'withhold_mismatch',
        'fee_mismatch',
        'settlement_mismatch',
        'duplicate_adjustment',
        'insufficient_merchant_balance',
        'out_of_order_event'
    )),
    severity             text        NOT NULL DEFAULT 'high' CHECK (severity IN ('low', 'medium', 'high', 'critical')),
    expected_state       jsonb       NOT NULL DEFAULT '{}'::jsonb,
    actual_state         jsonb       NOT NULL DEFAULT '{}'::jsonb,
    status               text        NOT NULL DEFAULT 'OPEN' CHECK (status IN ('OPEN', 'ACKNOWLEDGED', 'RESOLVED', 'IGNORED')),
    resolution_notes     text        NOT NULL DEFAULT '',
    resolved_by          text        NOT NULL DEFAULT '',
    resolved_at          timestamptz,
    idempotency_key      text        NOT NULL DEFAULT '',
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX dispute_recon_open_uq
    ON dispute_reconciliation_records (provider_code, provider_dispute_ref, mismatch_type)
    WHERE status IN ('OPEN', 'ACKNOWLEDGED') AND provider_dispute_ref <> '';
CREATE INDEX dispute_recon_status_idx
    ON dispute_reconciliation_records (status, severity, created_at DESC);

-- 16. Least-Privilege Runtime Permissions for wallet_app (Local PG & Neon Compatible).
GRANT SELECT, INSERT, UPDATE ON
    dispute_reason_mappings,
    disputes,
    dispute_assignments,
    dispute_evidence,
    dispute_submission_packages,
    dispute_submissions,
    dispute_deadlines,
    dispute_provider_events,
    dispute_financial_adjustments,
    dispute_reconciliation_records
    TO wallet_app;

GRANT SELECT, INSERT ON
    dispute_references,
    dispute_history,
    dispute_evidence_versions,
    dispute_evidence_access_log,
    dispute_notes
    TO wallet_app;

REVOKE UPDATE, DELETE ON
    dispute_references,
    dispute_history,
    dispute_evidence_versions,
    dispute_evidence_access_log,
    dispute_notes
    FROM wallet_app;

GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO wallet_app;

COMMIT;
