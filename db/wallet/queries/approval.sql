-- name: UpsertMerchantControl :one
INSERT INTO merchant_controls (merchant_id, status, suspend_reason, updated_by)
VALUES ($1, $2, $3, $4)
ON CONFLICT (merchant_id) DO UPDATE
SET status = EXCLUDED.status,
    suspend_reason = EXCLUDED.suspend_reason,
    updated_by = EXCLUDED.updated_by,
    updated_at = now()
RETURNING *;

-- name: GetMerchantControl :one
SELECT * FROM merchant_controls
WHERE merchant_id = $1;

-- name: UpsertMerchantMembership :one
INSERT INTO merchant_memberships (
    merchant_id, user_id, role_name, permissions, status, granted_by, revoked_by, revoked_at, version
)
VALUES (
    $1, $2, $3, $4, $5, $6, NULL, NULL, 1
)
ON CONFLICT (merchant_id, user_id) DO UPDATE
SET role_name = EXCLUDED.role_name,
    permissions = EXCLUDED.permissions,
    status = EXCLUDED.status,
    granted_by = EXCLUDED.granted_by,
    revoked_by = CASE WHEN EXCLUDED.status = 'active' THEN NULL ELSE merchant_memberships.revoked_by END,
    revoked_at = CASE WHEN EXCLUDED.status = 'active' THEN NULL ELSE merchant_memberships.revoked_at END,
    version = merchant_memberships.version + 1,
    updated_at = now()
RETURNING *;

-- name: GetMerchantMembership :one
SELECT * FROM merchant_memberships
WHERE merchant_id = $1 AND user_id = $2;

-- name: ListMerchantMemberships :many
SELECT * FROM merchant_memberships
WHERE merchant_id = @merchant_id
  AND (@status::text = '' OR status = @status::text)
ORDER BY created_at ASC, user_id ASC
LIMIT @page_size;

-- name: RevokeMerchantMembership :one
UPDATE merchant_memberships
SET status = @status,
    revoked_by = @revoked_by,
    revoked_at = now(),
    version = version + 1,
    updated_at = now()
WHERE merchant_id = @merchant_id AND user_id = @user_id
RETURNING *;

-- ---- Standalone Checkout Payment Refunds ----

-- name: CreatePaymentRefund :one
INSERT INTO payment_refunds (
    payment_id, merchant_id, amount, currency, destination_type,
    destination_wallet_id, provider_code, provider_refund_ref, status,
    reserve_tx_id, settle_tx_id, approval_request_id, idempotency_key,
    reason, actor_id, failure_code, failure_reason, completed_at
)
VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8, $9,
    $10, $11, $12, $13,
    $14, $15, $16, $17, $18
)
RETURNING *;

-- name: GetPaymentRefundByID :one
SELECT * FROM payment_refunds
WHERE id = $1;

-- name: GetPaymentRefundByKey :one
SELECT * FROM payment_refunds
WHERE payment_id = $1 AND idempotency_key = $2;

-- name: SumActiveOrSettledPaymentRefunds :one
SELECT coalesce(sum(amount), 0)::bigint
FROM payment_refunds
WHERE payment_id = $1
  AND status IN ('PENDING', 'PROCESSING', 'SUCCEEDED', 'UNKNOWN', 'REQUIRES_RECONCILIATION');

-- name: ListPaymentRefundsByPayment :many
SELECT * FROM payment_refunds
WHERE payment_id = $1
ORDER BY created_at DESC;

-- name: UpdatePaymentRefundStatus :one
UPDATE payment_refunds
SET status = @status,
    provider_refund_ref = CASE WHEN @provider_refund_ref::text <> '' THEN @provider_refund_ref::text ELSE provider_refund_ref END,
    settle_tx_id = COALESCE(@settle_tx_id, settle_tx_id),
    failure_code = @failure_code,
    failure_reason = @failure_reason,
    completed_at = COALESCE(@completed_at, completed_at),
    updated_at = now()
WHERE id = @id
RETURNING *;

-- ---- Approval Policies & Immutable Versioning ----

-- name: CreateApprovalPolicy :one
INSERT INTO approval_policies (
    merchant_id, name, description, operation_type, currency,
    active, current_version, active_version, created_by
)
VALUES (
    $1, $2, $3, $4, $5,
    $6, 1, $7, $8
)
RETURNING *;

-- name: GetApprovalPolicyByID :one
SELECT * FROM approval_policies
WHERE id = $1;

-- name: LockApprovalPolicyByID :one
SELECT * FROM approval_policies
WHERE id = $1
FOR UPDATE;

-- name: ListApprovalPolicies :many
SELECT * FROM approval_policies
WHERE merchant_id = @merchant_id
  AND (@operation_type::text = '' OR operation_type = @operation_type::text)
  AND (@active_only::boolean = false OR active = true)
ORDER BY created_at DESC, id DESC
LIMIT @page_size;

-- name: UpdateApprovalPolicyVersionPointers :one
UPDATE approval_policies
SET name = @name,
    description = @description,
    active = @active,
    current_version = @current_version,
    active_version = @active_version,
    updated_by = @updated_by,
    updated_at = now()
WHERE id = @id AND merchant_id = @merchant_id
RETURNING *;

-- name: InsertApprovalPolicyVersion :one
INSERT INTO approval_policy_versions (
    policy_id, merchant_id, version, operation_type, currency,
    min_amount_minor, max_amount_minor, risk_levels, priority, stage_mode,
    require_maker_checker, allow_multi_slot_same_approver, block_beneficiary_approver,
    block_policy_creator_approval, require_activation_approval, allow_controlled_reevaluation,
    approval_ttl_seconds, expiring_notice_seconds, escalation_after_seconds, escalation_role,
    effective_from, effective_until, created_by, change_reason
)
VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8, $9, $10,
    $11, $12, $13,
    $14, $15, $16,
    $17, $18, $19, $20,
    $21, $22, $23, $24
)
RETURNING *;

-- name: GetApprovalPolicyVersion :one
SELECT * FROM approval_policy_versions
WHERE policy_id = $1 AND version = $2;

-- name: GetApprovalPolicyVersionByID :one
SELECT * FROM approval_policy_versions
WHERE id = $1;

-- name: ListApprovalPolicyVersions :many
SELECT * FROM approval_policy_versions
WHERE policy_id = $1
ORDER BY version DESC;

-- name: InsertApprovalPolicyStage :one
INSERT INTO approval_policy_stages (
    policy_version_id, stage_order, name, allowed_roles,
    required_permissions, excluded_roles, min_approvals, quorum_total, allow_self_approval
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
RETURNING *;

-- name: ListApprovalPolicyStages :many
SELECT * FROM approval_policy_stages
WHERE policy_version_id = $1
ORDER BY stage_order ASC;

-- name: SelectApplicableApprovalPolicy :one
SELECT pv.*
FROM approval_policies p
JOIN approval_policy_versions pv
  ON pv.policy_id = p.id AND pv.version = p.active_version
WHERE p.merchant_id = @merchant_id
  AND p.active = true
  AND pv.operation_type = @operation_type
  AND (pv.currency = @currency::text OR (pv.currency = '' AND @currency::text = ''))
  AND pv.min_amount_minor <= @amount_minor::bigint
  AND (pv.max_amount_minor IS NULL OR @amount_minor::bigint <= pv.max_amount_minor)
  AND (cardinality(pv.risk_levels) = 0 OR @risk_level::text = ANY(pv.risk_levels))
  AND pv.effective_from <= @now::timestamptz
  AND (pv.effective_until IS NULL OR pv.effective_until > @now::timestamptz)
ORDER BY pv.priority ASC, pv.currency DESC, pv.min_amount_minor DESC, pv.version DESC
LIMIT 1;

-- ---- Approval Requests, Snapshots, Stages & Decisions ----

-- name: CreateApprovalRequest :one
INSERT INTO approval_requests (
    merchant_id, operation_type, target_type, target_id, amount_minor, currency,
    risk_level, initiated_by, policy_id, policy_version, policy_version_id,
    stage_mode, current_stage_order, total_stages, request_digest, digest_hmac,
    status, idempotency_key, reason, expires_at, escalate_at
)
VALUES (
    $1, $2, $3, $4, $5, $6,
    $7, $8, $9, $10, $11,
    $12, $13, $14, $15, $16,
    $17, $18, $19, $20, $21
)
RETURNING *;

-- name: GetApprovalRequestByID :one
SELECT * FROM approval_requests
WHERE id = $1;

-- name: LockApprovalRequestByID :one
SELECT * FROM approval_requests
WHERE id = $1
FOR UPDATE;

-- name: GetApprovalRequestByIdempKey :one
SELECT * FROM approval_requests
WHERE merchant_id = $1 AND idempotency_key = $2;

-- name: GetOpenApprovalRequestByDigest :one
SELECT * FROM approval_requests
WHERE merchant_id = $1
  AND operation_type = $2
  AND target_id = $3
  AND request_digest = $4
  AND status IN ('PENDING_APPROVAL', 'IN_REVIEW', 'APPROVED', 'EXECUTION_QUEUED', 'EXECUTING')
LIMIT 1;

-- name: ListApprovalRequests :many
SELECT * FROM approval_requests
WHERE (@has_merchant::boolean = false OR merchant_id = @merchant_id::uuid)
  AND (@status::text = '' OR status = @status::text)
  AND (@operation_type::text = '' OR operation_type = @operation_type::text)
  AND (@has_initiator::boolean = false OR initiated_by = @initiated_by::uuid)
  AND (@has_cursor::boolean = false OR (created_at, id) < (@cursor_created_at::timestamptz, @cursor_id::uuid))
ORDER BY created_at DESC, id DESC
LIMIT @page_size;

-- name: ListPendingApprovalsForMember :many
SELECT DISTINCT r.*
FROM approval_requests r
JOIN approval_stages st ON st.approval_request_id = r.id
JOIN merchant_memberships m ON m.merchant_id = r.merchant_id AND m.user_id = @user_id
WHERE m.status = 'active'
  AND r.status IN ('PENDING_APPROVAL', 'IN_REVIEW')
  AND st.status = 'ACTIVE'
  AND (
      m.role_name = ANY(st.allowed_roles)
      OR (st.escalated = true AND r.escalated_to_role <> '' AND m.role_name = r.escalated_to_role)
  )
  AND NOT (m.role_name = ANY(st.excluded_roles))
ORDER BY r.expires_at ASC, r.created_at DESC
LIMIT @page_size;

-- name: UpdateApprovalRequestState :one
UPDATE approval_requests
SET status = @status,
    current_stage_order = @current_stage_order,
    policy_id = @policy_id,
    policy_version = @policy_version,
    policy_version_id = @policy_version_id,
    stage_mode = @stage_mode,
    total_stages = @total_stages,
    rejection_reason = CASE WHEN @rejection_reason::text <> '' THEN @rejection_reason::text ELSE rejection_reason END,
    cancellation_reason = CASE WHEN @cancellation_reason::text <> '' THEN @cancellation_reason::text ELSE cancellation_reason END,
    approved_at = COALESCE(@approved_at, approved_at),
    rejected_at = COALESCE(@rejected_at, rejected_at),
    expired_at = COALESCE(@expired_at, expired_at),
    cancelled_at = COALESCE(@cancelled_at, cancelled_at),
    executed_at = COALESCE(@executed_at, executed_at),
    version = version + 1,
    updated_at = now()
WHERE id = @id AND version = @expected_version
RETURNING *;

-- name: InsertApprovalRequestSnapshot :one
INSERT INTO approval_request_snapshots (
    approval_request_id, merchant_id, initiated_by, operation_type, target_type,
    target_id, amount_minor, currency, recipient_ref, recipient_user_id,
    policy_id, policy_version, canonical_params, canonical_payload,
    digest_sha256, digest_hmac, expires_at
)
VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8, $9, $10,
    $11, $12, $13, $14,
    $15, $16, $17
)
RETURNING *;

-- name: GetApprovalRequestSnapshot :one
SELECT * FROM approval_request_snapshots
WHERE approval_request_id = $1;

-- name: InsertApprovalStage :one
INSERT INTO approval_stages (
    approval_request_id, merchant_id, stage_order, name, allowed_roles,
    required_permissions, excluded_roles, required_approvals, allow_self_approval,
    status, activated_at
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
RETURNING *;

-- name: ListApprovalStages :many
SELECT * FROM approval_stages
WHERE approval_request_id = $1
ORDER BY stage_order ASC;

-- name: LockApprovalStageByID :one
SELECT * FROM approval_stages
WHERE id = $1
FOR UPDATE;

-- name: UpdateApprovalStageProgress :one
UPDATE approval_stages
SET approved_count = @approved_count,
    status = @status,
    escalated = @escalated,
    activated_at = COALESCE(@activated_at, activated_at),
    completed_at = COALESCE(@completed_at, completed_at),
    updated_at = now()
WHERE id = @id
RETURNING *;

-- name: InsertApprovalDecision :one
INSERT INTO approval_decisions (
    approval_request_id, stage_id, merchant_id, approver_id, delegated_from,
    actor_role, actor_permissions, decision, reason, request_digest,
    idempotency_key, correlation_id
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
RETURNING *;

-- name: ListApprovalDecisions :many
SELECT * FROM approval_decisions
WHERE approval_request_id = $1
ORDER BY created_at ASC, id ASC;

-- name: CountApproverOtherStageVotes :one
SELECT count(*)::int
FROM approval_decisions d
WHERE d.approval_request_id = $1
  AND d.approver_id = $2
  AND d.stage_id <> $3
  AND d.decision = 'APPROVE';

-- ---- Durable Execution Records & Recovery ----

-- name: CreateApprovalExecutionRecord :one
INSERT INTO approval_execution_records (
    approval_request_id, merchant_id, operation_type, target_type,
    target_id, idempotency_key, request_digest, status, next_attempt_at
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
RETURNING *;

-- name: GetApprovalExecutionByRequestID :one
SELECT * FROM approval_execution_records
WHERE approval_request_id = $1;

-- name: GetApprovalExecutionByID :one
SELECT * FROM approval_execution_records
WHERE id = $1;

-- name: ClaimDueApprovalExecutions :many
WITH picked AS (
    SELECT id
    FROM approval_execution_records
    WHERE status IN ('QUEUED', 'FAILED')
      AND attempt_count < max_attempts
      AND next_attempt_at <= @now::timestamptz
    ORDER BY next_attempt_at ASC, created_at ASC, id ASC
    FOR UPDATE SKIP LOCKED
    LIMIT @batch_size
)
UPDATE approval_execution_records er
SET status = 'EXECUTING',
    lease_owner = @lease_owner,
    lease_expires_at = @lease_expires_at,
    fencing_token = er.fencing_token + 1,
    updated_at = now()
FROM picked
WHERE er.id = picked.id
RETURNING er.*;

-- name: ClaimApprovalExecutionByRequestID :one
UPDATE approval_execution_records
SET status = 'EXECUTING',
    lease_owner = @lease_owner,
    lease_expires_at = @lease_expires_at,
    fencing_token = fencing_token + 1,
    updated_at = now()
WHERE approval_request_id = @approval_request_id
  AND status IN ('QUEUED', 'FAILED', 'REQUIRES_REVIEW')
  AND (lease_expires_at IS NULL OR lease_expires_at <= @now::timestamptz)
RETURNING *;

-- name: RecoverExpiredApprovalLeases :many
UPDATE approval_execution_records
SET status = 'QUEUED',
    lease_owner = '',
    lease_expires_at = NULL,
    next_attempt_at = @now::timestamptz,
    fencing_token = fencing_token + 1,
    failure_code = CASE WHEN failure_code = '' THEN 'lease_expired' ELSE failure_code END,
    failure_reason = CASE WHEN failure_reason = '' THEN 'execution worker lease expired prior to completion' ELSE failure_reason END,
    updated_at = now()
WHERE status = 'EXECUTING'
  AND lease_expires_at IS NOT NULL
  AND lease_expires_at <= @now::timestamptz
RETURNING *;

-- name: UpdateApprovalExecutionWithFence :one
UPDATE approval_execution_records
SET status = @status,
    attempt_count = @attempt_count,
    next_attempt_at = @next_attempt_at,
    lease_owner = '',
    lease_expires_at = NULL,
    result_ref = CASE WHEN @result_ref::text <> '' THEN @result_ref::text ELSE result_ref END,
    execution_ledger_tx_id = COALESCE(@execution_ledger_tx_id, execution_ledger_tx_id),
    result_metadata = COALESCE(@result_metadata, result_metadata),
    failure_code = @failure_code,
    failure_reason = @failure_reason,
    completed_at = COALESCE(@completed_at, completed_at),
    updated_at = now()
WHERE id = @id AND fencing_token = @fencing_token
RETURNING *;

-- ---- Expiration Warning, Expiry & Escalation Sweeps ----

-- name: ListRequestsDueForExpiringNotice :many
SELECT * FROM approval_requests
WHERE status IN ('PENDING_APPROVAL', 'IN_REVIEW')
  AND expiring_notified_at IS NULL
  AND expires_at > @now::timestamptz
  AND expires_at <= @notice_cutoff::timestamptz
ORDER BY expires_at ASC
FOR UPDATE SKIP LOCKED
LIMIT @batch_size;

-- name: MarkApprovalExpiringNotified :one
UPDATE approval_requests
SET expiring_notified_at = @now,
    updated_at = now()
WHERE id = $1
RETURNING *;

-- name: ClaimDueExpiredApprovalRequests :many
SELECT * FROM approval_requests
WHERE status IN ('PENDING_APPROVAL', 'IN_REVIEW', 'APPROVED')
  AND expires_at <= @now::timestamptz
ORDER BY expires_at ASC
FOR UPDATE SKIP LOCKED
LIMIT @batch_size;

-- name: ClaimDueEscalationRequests :many
SELECT * FROM approval_requests
WHERE status IN ('PENDING_APPROVAL', 'IN_REVIEW')
  AND escalate_at IS NOT NULL
  AND escalated_at IS NULL
  AND escalate_at <= @now::timestamptz
  AND expires_at > @now::timestamptz
ORDER BY escalate_at ASC
FOR UPDATE SKIP LOCKED
LIMIT @batch_size;

-- name: MarkApprovalEscalated :one
UPDATE approval_requests
SET escalated_at = @now,
    escalated_to_role = @escalated_to_role,
    version = version + 1,
    updated_at = now()
WHERE id = @id
RETURNING *;

-- ---- Delegations & Audit Events ----

-- name: CreateApprovalDelegation :one
INSERT INTO approval_delegations (
    merchant_id, delegator_id, delegate_id, operation_types,
    status, starts_at, expires_at, reason
)
VALUES ($1, $2, $3, $4, 'active', $5, $6, $7)
RETURNING *;

-- name: GetActiveDelegation :one
SELECT * FROM approval_delegations
WHERE merchant_id = $1
  AND delegate_id = $2
  AND status = 'active'
  AND starts_at <= @now::timestamptz
  AND expires_at > @now::timestamptz
  AND (cardinality(operation_types) = 0 OR @operation_type::text = ANY(operation_types))
ORDER BY created_at DESC
LIMIT 1;

-- name: ListApprovalDelegations :many
SELECT * FROM approval_delegations
WHERE merchant_id = @merchant_id
  AND (@has_user::boolean = false OR delegator_id = @user_id::uuid OR delegate_id = @user_id::uuid)
ORDER BY created_at DESC
LIMIT @page_size;

-- name: RevokeApprovalDelegation :one
UPDATE approval_delegations
SET status = 'revoked',
    revoked_by = @revoked_by,
    revoked_at = now(),
    updated_at = now()
WHERE id = @id AND merchant_id = @merchant_id AND status = 'active'
RETURNING *;

-- name: InsertApprovalAuditEvent :one
INSERT INTO approval_audit_events (
    approval_request_id, merchant_id, actor_id, actor_role, actor_permissions,
    event_type, from_state, to_state, decision, policy_id, policy_version,
    request_digest, execution_ref, reason, correlation_id, metadata
)
VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8, $9, $10, $11,
    $12, $13, $14, $15, $16
)
RETURNING *;

-- name: ListApprovalAuditEvents :many
SELECT * FROM approval_audit_events
WHERE (@has_request::boolean = false OR approval_request_id = @approval_request_id::uuid)
  AND (@has_merchant::boolean = false OR merchant_id = @merchant_id::uuid)
ORDER BY id ASC
LIMIT @page_size;

-- name: GetApprovalSummaryMetrics :one
SELECT
    count(*)::bigint AS total_requests,
    count(*) FILTER (WHERE status IN ('PENDING_APPROVAL', 'IN_REVIEW'))::bigint AS pending_count,
    count(*) FILTER (WHERE status = 'APPROVED' OR status = 'EXECUTION_QUEUED' OR status = 'EXECUTING')::bigint AS awaiting_execution_count,
    count(*) FILTER (WHERE status = 'EXECUTION_SUCCEEDED')::bigint AS execution_succeeded_count,
    count(*) FILTER (WHERE status = 'EXECUTION_FAILED' OR status = 'EXECUTION_REQUIRES_REVIEW')::bigint AS execution_failed_or_review_count,
    count(*) FILTER (WHERE status = 'REJECTED')::bigint AS rejected_count,
    count(*) FILTER (WHERE status = 'EXPIRED')::bigint AS expired_count
FROM approval_requests
WHERE (@has_merchant::boolean = false OR merchant_id = @merchant_id::uuid);
