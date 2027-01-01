-- name: GetDisputeReasonMapping :one
SELECT *
FROM dispute_reason_mappings
WHERE provider_code = $1
  AND provider_reason_code = $2
  AND active = true;

-- name: ListDisputeReasonMappings :many
SELECT *
FROM dispute_reason_mappings
WHERE active = true
ORDER BY provider_code ASC, provider_reason_code ASC;

-- name: CreateDispute :one
INSERT INTO disputes (
    merchant_id, customer_id, dispute_category, status, financial_status,
    normalized_reason, provider_code, provider_dispute_ref, provider_reason_code,
    provider_reason_desc, network, priority, severity, amount, currency,
    payment_id, refund_id, payment_link_id, checkout_session_id,
    subscription_id, invoice_id, billing_cycle_id,
    escrow_id, escrow_release_id, escrow_refund_id, split_allocation_id, payout_id,
    primary_deadline_at, primary_deadline_source,
    transaction_snapshot, provider_metadata, idempotency_key, created_by, correlation_id
)
VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8, $9,
    $10, $11, $12, $13, $14, $15,
    $16, $17, $18, $19,
    $20, $21, $22,
    $23, $24, $25, $26, $27,
    $28, $29,
    $30, $31, $32, $33, $34
)
RETURNING *;

-- name: GetDisputeByID :one
SELECT * FROM disputes WHERE id = $1;

-- name: LockDisputeByID :one
SELECT * FROM disputes WHERE id = $1 FOR UPDATE;

-- name: GetDisputeByIdempotencyKey :one
SELECT * FROM disputes
WHERE merchant_id = $1 AND idempotency_key = $2;

-- name: GetDisputeByProviderRef :one
SELECT * FROM disputes
WHERE provider_code = $1 AND provider_dispute_ref = $2;

-- name: LockDisputeByProviderRef :one
SELECT * FROM disputes
WHERE provider_code = $1 AND provider_dispute_ref = $2
FOR UPDATE;

-- name: UpdateDisputeLifecycle :one
UPDATE disputes
SET status                  = @status,
    outcome                 = @outcome,
    outcome_source          = @outcome_source,
    financial_status        = @financial_status,
    won_amount              = @won_amount,
    lost_amount             = @lost_amount,
    fee_amount              = @fee_amount,
    primary_deadline_at     = @primary_deadline_at,
    primary_deadline_source = @primary_deadline_source,
    provider_metadata       = @provider_metadata,
    resolution_reason       = @resolution_reason,
    resolution_ref          = @resolution_ref,
    resolved_at             = @resolved_at,
    closed_at               = @closed_at,
    version                 = version + 1,
    updated_at              = now()
WHERE id = @id
  AND version = @expected_version
RETURNING *;

-- name: UpdateDisputeAssignee :one
UPDATE disputes
SET assigned_to = @assigned_to,
    assigned_at = @assigned_at,
    version     = version + 1,
    updated_at  = now()
WHERE id = @id
RETURNING *;

-- name: InsertDisputeReference :one
INSERT INTO dispute_references (
    dispute_id, merchant_id, entity_type, entity_id, snapshot
)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (dispute_id, entity_type, entity_id) DO NOTHING
RETURNING *;

-- name: ListDisputeReferences :many
SELECT * FROM dispute_references
WHERE dispute_id = $1
ORDER BY created_at ASC;

-- name: AppendDisputeHistory :one
INSERT INTO dispute_history (
    dispute_id, merchant_id, event_type, from_status, to_status,
    actor_type, actor_id, actor_role, reason, metadata, correlation_id
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
RETURNING *;

-- name: ListDisputeHistory :many
SELECT * FROM dispute_history
WHERE dispute_id = $1
ORDER BY id ASC;

-- name: DeactivateActiveDisputeAssignment :exec
UPDATE dispute_assignments
SET active        = false,
    unassigned_at = now()
WHERE dispute_id = $1
  AND active = true;

-- name: InsertDisputeAssignment :one
INSERT INTO dispute_assignments (
    dispute_id, merchant_id, assignee_id, assigned_by, active, reason
)
VALUES ($1, $2, $3, $4, true, $5)
RETURNING *;

-- name: CreateDisputeEvidence :one
INSERT INTO dispute_evidence (
    dispute_id, merchant_id, evidence_category, created_by
)
VALUES ($1, $2, $3, $4)
RETURNING *;

-- name: GetDisputeEvidenceByID :one
SELECT * FROM dispute_evidence WHERE id = $1;

-- name: LockDisputeEvidenceByID :one
SELECT * FROM dispute_evidence WHERE id = $1 FOR UPDATE;

-- name: ListDisputeEvidenceByDispute :many
SELECT * FROM dispute_evidence
WHERE dispute_id = $1
ORDER BY created_at ASC, id ASC;

-- name: IncrementDisputeEvidenceVersion :one
UPDATE dispute_evidence
SET current_version = current_version + 1,
    review_status   = 'pending_review',
    reviewed_by     = NULL,
    reviewed_at     = NULL,
    review_notes    = '',
    updated_at      = now()
WHERE id = @id
  AND locked = false
  AND status = 'active'
RETURNING *;

-- name: ReviewDisputeEvidence :one
UPDATE dispute_evidence
SET review_status = @review_status,
    reviewed_by   = @reviewed_by,
    reviewed_at   = now(),
    review_notes  = @review_notes,
    updated_at    = now()
WHERE id = @id
  AND status = 'active'
RETURNING *;

-- name: LockDisputeEvidenceSet :exec
UPDATE dispute_evidence
SET locked       = true,
    review_status = 'submitted',
    updated_at   = now()
WHERE dispute_id = $1
  AND id = ANY(@evidence_ids::uuid[])
  AND status = 'active';

-- name: InsertDisputeEvidenceVersion :one
INSERT INTO dispute_evidence_versions (
    dispute_id, evidence_id, merchant_id, version, original_filename,
    media_type, file_size, storage_bucket, storage_key, content_sha256,
    malware_scan_status, malware_scan_engine, uploaded_by, metadata
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
RETURNING *;

-- name: GetDisputeEvidenceVersionByID :one
SELECT * FROM dispute_evidence_versions WHERE id = $1;

-- name: ListDisputeEvidenceVersionsByDispute :many
SELECT * FROM dispute_evidence_versions
WHERE dispute_id = $1
ORDER BY created_at ASC, version ASC;

-- name: ListDisputeEvidenceVersionsByIDs :many
SELECT * FROM dispute_evidence_versions
WHERE dispute_id = $1
  AND id = ANY(@version_ids::uuid[])
ORDER BY created_at ASC, version ASC;

-- name: AppendDisputeEvidenceAccessLog :one
INSERT INTO dispute_evidence_access_log (
    evidence_id, evidence_version_id, dispute_id, merchant_id,
    actor_id, actor_role, action, reason, correlation_id
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
RETURNING *;

-- name: GetNextSubmissionPackageVersion :one
SELECT COALESCE(max(package_version), 0)::integer + 1 AS next_version
FROM dispute_submission_packages
WHERE dispute_id = $1;

-- name: CreateSubmissionPackage :one
INSERT INTO dispute_submission_packages (
    dispute_id, merchant_id, package_version, manifest, manifest_sha256,
    evidence_version_ids, summary_statement, status, approval_request_id,
    locked, created_by
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
RETURNING *;

-- name: GetSubmissionPackageByID :one
SELECT * FROM dispute_submission_packages WHERE id = $1;

-- name: LockSubmissionPackageByID :one
SELECT * FROM dispute_submission_packages WHERE id = $1 FOR UPDATE;

-- name: ListSubmissionPackagesByDispute :many
SELECT * FROM dispute_submission_packages
WHERE dispute_id = $1
ORDER BY package_version DESC;

-- name: UpdateSubmissionPackageStatus :one
UPDATE dispute_submission_packages
SET status              = @status,
    approval_request_id = COALESCE(@approval_request_id, approval_request_id),
    locked              = @locked,
    submitted_at        = COALESCE(@submitted_at, submitted_at),
    version             = version + 1,
    updated_at          = now()
WHERE id = @id
RETURNING *;

-- name: CreateDisputeSubmission :one
INSERT INTO dispute_submissions (
    dispute_id, package_id, merchant_id, provider_code, idempotency_key,
    status, max_attempts, next_attempt_at, approval_request_id, created_by
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
RETURNING *;

-- name: GetDisputeSubmissionByID :one
SELECT * FROM dispute_submissions WHERE id = $1;

-- name: LockDisputeSubmissionByID :one
SELECT * FROM dispute_submissions WHERE id = $1 FOR UPDATE;

-- name: GetDisputeSubmissionByPackageID :one
SELECT * FROM dispute_submissions WHERE package_id = $1;

-- name: GetDisputeSubmissionByIdempotencyKey :one
SELECT * FROM dispute_submissions WHERE idempotency_key = $1;

-- name: ListDisputeSubmissionsByDispute :many
SELECT * FROM dispute_submissions
WHERE dispute_id = $1
ORDER BY created_at DESC;

-- name: ListStuckDisputeSubmissions :many
SELECT * FROM dispute_submissions
WHERE status IN ('QUEUED', 'FAILED', 'UNKNOWN', 'SUBMITTING', 'REQUIRES_RECONCILIATION')
ORDER BY next_attempt_at ASC, created_at ASC
LIMIT $1;

-- name: CreateDisputeDeadline :one
INSERT INTO dispute_deadlines (
    dispute_id, merchant_id, deadline_type, source, due_at,
    source_timezone, warning_lead_minutes, status, metadata
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
RETURNING *;

-- name: GetDisputeDeadlineByID :one
SELECT * FROM dispute_deadlines WHERE id = $1;

-- name: LockDisputeDeadlineByID :one
SELECT * FROM dispute_deadlines WHERE id = $1 FOR UPDATE;

-- name: ListDisputeDeadlinesByDispute :many
SELECT * FROM dispute_deadlines
WHERE dispute_id = $1
ORDER BY due_at ASC, created_at ASC;

-- name: SupersedeActiveDeadlines :exec
UPDATE dispute_deadlines
SET status        = 'SUPERSEDED',
    superseded_by = @superseded_by,
    updated_at    = now()
WHERE dispute_id = @dispute_id
  AND deadline_type = @deadline_type
  AND status IN ('ACTIVE', 'WARNING_SENT')
  AND id <> @superseded_by;

-- name: MarkDisputeDeadlinesSatisfied :exec
UPDATE dispute_deadlines
SET status     = 'SATISFIED',
    updated_at = now()
WHERE dispute_id = $1
  AND status IN ('ACTIVE', 'WARNING_SENT', 'ESCALATED');

-- name: ListApproachingDisputeDeadlines :many
SELECT dd.*
FROM dispute_deadlines dd
JOIN disputes d ON d.id = dd.dispute_id
WHERE (@merchant_id::uuid = '00000000-0000-0000-0000-000000000000'::uuid OR dd.merchant_id = @merchant_id)
  AND dd.status IN ('ACTIVE', 'WARNING_SENT', 'ESCALATED')
  AND dd.due_at <= @horizon
ORDER BY dd.due_at ASC
LIMIT @limit_rows;

-- name: InsertDisputeProviderEvent :one
INSERT INTO dispute_provider_events (
    dispute_id, provider_code, provider_event_id, provider_dispute_ref,
    provider_payment_ref, event_type, normalized_status, occurred_at,
    processed_status, payload, error_message
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
ON CONFLICT (provider_code, provider_event_id) DO NOTHING
RETURNING *;

-- name: UpdateDisputeProviderEventProcessed :exec
UPDATE dispute_provider_events
SET dispute_id       = COALESCE($2, dispute_id),
    processed_status = $3,
    error_message    = $4
WHERE id = $1;

-- name: ListDisputeProviderEventsByDispute :many
SELECT * FROM dispute_provider_events
WHERE dispute_id = $1
ORDER BY occurred_at ASC, created_at ASC;

-- name: CreateDisputeAdjustment :one
INSERT INTO dispute_financial_adjustments (
    dispute_id, merchant_id, adjustment_type, status, source, amount, currency,
    uses_withheld, ledger_tx_id, refund_id, reverses_adjustment_id,
    approval_request_id, provider_adjustment_ref, idempotency_key,
    failure_code, failure_reason, actor_id, metadata
)
VALUES (
    $1, $2, $3, $4, $5, $6, $7,
    $8, $9, $10, $11,
    $12, $13, $14,
    $15, $16, $17, $18
)
RETURNING *;

-- name: GetDisputeAdjustmentByID :one
SELECT * FROM dispute_financial_adjustments WHERE id = $1;

-- name: LockDisputeAdjustmentByID :one
SELECT * FROM dispute_financial_adjustments WHERE id = $1 FOR UPDATE;

-- name: GetDisputeAdjustmentByIdempotencyKey :one
SELECT * FROM dispute_financial_adjustments WHERE idempotency_key = $1;

-- name: ListDisputeAdjustmentsByDispute :many
SELECT * FROM dispute_financial_adjustments
WHERE dispute_id = $1
ORDER BY created_at ASC, id ASC;

-- name: UpdateDisputeAdjustmentStatus :one
UPDATE dispute_financial_adjustments
SET status        = @status,
    ledger_tx_id  = COALESCE(@ledger_tx_id, ledger_tx_id),
    refund_id     = COALESCE(@refund_id, refund_id),
    failure_code  = @failure_code,
    failure_reason = @failure_reason,
    updated_at    = now()
WHERE id = @id
RETURNING *;

-- name: AppendDisputeNote :one
INSERT INTO dispute_notes (
    dispute_id, merchant_id, author_id, author_role, visibility, body
)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING *;

-- name: ListDisputeNotesByDispute :many
SELECT * FROM dispute_notes
WHERE dispute_id = $1
ORDER BY created_at ASC, id ASC;

-- name: CreateDisputeReconciliationRecord :one
INSERT INTO dispute_reconciliation_records (
    dispute_id, merchant_id, provider_code, provider_dispute_ref,
    mismatch_type, severity, expected_state, actual_state,
    status, resolution_notes, idempotency_key
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
RETURNING *;

-- name: ListDisputeReconciliationRecords :many
SELECT * FROM dispute_reconciliation_records
WHERE (@status::text = '' OR status = @status)
  AND (@provider_code::text = '' OR provider_code = @provider_code)
  AND (@merchant_id::uuid = '00000000-0000-0000-0000-000000000000'::uuid OR merchant_id = @merchant_id)
ORDER BY created_at DESC
LIMIT @limit_rows;

-- name: ResolveDisputeReconciliationRecord :one
UPDATE dispute_reconciliation_records
SET status           = @status,
    resolution_notes = @resolution_notes,
    resolved_by      = @resolved_by,
    resolved_at      = now(),
    updated_at       = now()
WHERE id = @id
RETURNING *;

-- name: GetActiveEscrowDisputesCount :one
SELECT count(*)::bigint
FROM disputes
WHERE escrow_id = $1
  AND status NOT IN ('WON', 'WITHDRAWN', 'CLOSED', 'EXPIRED');

-- name: ListTransactionEntriesForReversal :many
SELECT account_id, direction::text AS direction, amount, currency
FROM entries
WHERE transaction_id = $1
ORDER BY id ASC;

