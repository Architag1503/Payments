-- name: CreateBeneficiary :one
INSERT INTO beneficiaries (
    merchant_id, display_name, beneficiary_type, settlement_mode,
    wallet_id, currency, provider_code, provider_beneficiary_ref,
    payout_method, kyc_status, status, metadata
)
VALUES (
    $1, $2, $3, $4,
    $5, $6, $7, $8,
    $9, $10, $11, $12
)
RETURNING *;

-- name: GetBeneficiaryByID :one
SELECT * FROM beneficiaries
WHERE id = $1;

-- name: LockBeneficiaryByID :one
SELECT * FROM beneficiaries
WHERE id = $1
FOR UPDATE;

-- name: ListBeneficiariesByMerchant :many
SELECT * FROM beneficiaries
WHERE merchant_id = @merchant_id
  AND (@status::text = '' OR status = @status::text)
  AND (@currency::text = '' OR currency = @currency::text)
ORDER BY created_at DESC, id DESC
LIMIT @page_size;

-- name: UpdateBeneficiaryStatus :one
UPDATE beneficiaries
SET status = @status,
    kyc_status = COALESCE(NULLIF(@kyc_status::text, ''), kyc_status),
    updated_at = now()
WHERE id = @id AND merchant_id = @merchant_id
RETURNING *;

-- name: CreateSplitConfiguration :one
INSERT INTO split_configurations (
    merchant_id, name, description, currency, active, current_version,
    platform_fee_bps, platform_fee_fixed_minor, platform_fee_mode,
    remainder_policy, remainder_beneficiary_id, rounding_mode, effective_at
)
VALUES (
    $1, $2, $3, $4, $5, 1,
    $6, $7, $8,
    $9, $10, $11, $12
)
RETURNING *;

-- name: GetSplitConfigurationByID :one
SELECT * FROM split_configurations
WHERE id = $1;

-- name: LockSplitConfigurationByID :one
SELECT * FROM split_configurations
WHERE id = $1
FOR UPDATE;

-- name: ListSplitConfigurationsByMerchant :many
SELECT * FROM split_configurations
WHERE merchant_id = @merchant_id
  AND (@active_only::boolean = false OR active = true)
  AND (@currency::text = '' OR currency = @currency::text)
ORDER BY created_at DESC, id DESC
LIMIT @page_size;

-- name: UpdateSplitConfigurationHeader :one
UPDATE split_configurations
SET name = @name,
    description = @description,
    active = @active,
    current_version = current_version + 1,
    platform_fee_bps = @platform_fee_bps,
    platform_fee_fixed_minor = @platform_fee_fixed_minor,
    platform_fee_mode = @platform_fee_mode,
    remainder_policy = @remainder_policy,
    remainder_beneficiary_id = @remainder_beneficiary_id,
    rounding_mode = @rounding_mode,
    effective_at = @effective_at,
    updated_at = now()
WHERE id = @id AND merchant_id = @merchant_id
RETURNING *;

-- name: InsertSplitConfigurationVersion :one
INSERT INTO split_configuration_versions (
    split_config_id, version, currency, platform_fee_bps, platform_fee_fixed_minor,
    platform_fee_mode, remainder_policy, remainder_beneficiary_id, rounding_mode,
    rules_snapshot, active, effective_at, created_by
)
VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8, $9,
    $10, $11, $12, $13
)
RETURNING *;

-- name: GetSplitConfigurationVersion :one
SELECT * FROM split_configuration_versions
WHERE split_config_id = $1 AND version = $2;

-- name: ListSplitConfigurationVersions :many
SELECT * FROM split_configuration_versions
WHERE split_config_id = $1
ORDER BY version DESC;

-- name: InsertSplitConfigurationRule :one
INSERT INTO split_configuration_rules (
    split_config_id, version, beneficiary_id, allocation_type,
    percentage_bps, percentage_exact, fixed_amount_minor, priority
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
RETURNING *;

-- name: ListSplitConfigurationRules :many
SELECT * FROM split_configuration_rules
WHERE split_config_id = $1 AND version = $2
ORDER BY priority ASC, beneficiary_id ASC;

-- name: AttachSplitConfigToPaymentLink :one
UPDATE payment_links
SET split_config_id = @split_config_id,
    split_config_version = @split_config_version,
    updated_at = now()
WHERE id = @id AND merchant_id = @merchant_id
RETURNING *;

-- name: CreateEscrowArrangement :one
INSERT INTO escrow_arrangements (
    merchant_id, merchant_wallet_id, customer_id, payer_wallet_id,
    payment_link_id, split_config_id, split_config_version,
    title, description, currency, expected_amount,
    funding_mode, settlement_mode, auto_hold, status,
    release_condition, expires_at, idempotency_key, metadata
)
VALUES (
    $1, $2, $3, $4,
    $5, $6, $7,
    $8, $9, $10, $11,
    $12, $13, $14, $15,
    $16, $17, $18, $19
)
RETURNING *;

-- name: GetEscrowByID :one
SELECT * FROM escrow_arrangements
WHERE id = $1;

-- name: LockEscrowByID :one
SELECT * FROM escrow_arrangements
WHERE id = $1
FOR UPDATE;

-- name: GetEscrowByPaymentLinkID :one
SELECT * FROM escrow_arrangements
WHERE payment_link_id = $1;

-- name: GetEscrowByMerchantAndKey :one
SELECT * FROM escrow_arrangements
WHERE merchant_id = $1 AND idempotency_key = $2;

-- name: ListEscrows :many
SELECT * FROM escrow_arrangements
WHERE (@has_merchant::boolean = false OR merchant_id = @merchant_id::uuid)
  AND (@has_customer::boolean = false OR customer_id = @customer_id::uuid)
  AND (@status::text = '' OR status = @status::text)
  AND (@currency::text = '' OR currency = @currency::text)
  AND (
    @has_cursor::boolean = false
    OR (created_at, id) < (@cursor_created_at::timestamptz, @cursor_id::uuid)
  )
ORDER BY created_at DESC, id DESC
LIMIT @page_size;

-- name: AttachEscrowPaymentTarget :one
UPDATE escrow_arrangements
SET status = CASE WHEN status = 'CREATED' THEN 'AWAITING_PAYMENT' ELSE status END,
    primary_payment_id = COALESCE(@primary_payment_id, primary_payment_id),
    payment_link_id = COALESCE(@payment_link_id, payment_link_id),
    customer_id = COALESCE(@customer_id, customer_id),
    payer_wallet_id = COALESCE(@payer_wallet_id, payer_wallet_id),
    provider_code = CASE WHEN @provider_code::text <> '' THEN @provider_code::text ELSE provider_code END,
    provider_auth_ref = CASE WHEN @provider_auth_ref::text <> '' THEN @provider_auth_ref::text ELSE provider_auth_ref END,
    auth_status = CASE WHEN @auth_status::text <> '' THEN @auth_status::text ELSE auth_status END,
    auth_expires_at = COALESCE(@auth_expires_at, auth_expires_at),
    version = version + 1,
    updated_at = now()
WHERE id = @id
RETURNING *;

-- name: UpdateEscrowFundingState :one
UPDATE escrow_arrangements
SET status = @status,
    funded_amount = @funded_amount,
    held_amount = @held_amount,
    released_amount = @released_amount,
    refunded_amount = @refunded_amount,
    pending_release_amount = @pending_release_amount,
    pending_refund_amount = @pending_refund_amount,
    primary_payment_id = COALESCE(@primary_payment_id, primary_payment_id),
    payer_wallet_id = COALESCE(@payer_wallet_id, payer_wallet_id),
    customer_id = COALESCE(@customer_id, customer_id),
    provider_code = CASE WHEN @provider_code::text <> '' THEN @provider_code::text ELSE provider_code END,
    provider_auth_ref = CASE WHEN @provider_auth_ref::text <> '' THEN @provider_auth_ref::text ELSE provider_auth_ref END,
    auth_status = CASE WHEN @auth_status::text <> '' THEN @auth_status::text ELSE auth_status END,
    funding_tx_id = COALESCE(@funding_tx_id, funding_tx_id),
    funded_at = COALESCE(@funded_at, funded_at),
    held_at = COALESCE(@held_at, held_at),
    pre_dispute_status = @pre_dispute_status,
    dispute_reason = @dispute_reason,
    disputed_at = @disputed_at,
    dispute_resolved_at = @dispute_resolved_at,
    dispute_resolution = @dispute_resolution,
    cancelled_at = @cancelled_at,
    expired_at = @expired_at,
    version = version + 1,
    updated_at = now()
WHERE id = @id
RETURNING *;

-- name: ListDueExpiringEscrows :many
SELECT * FROM escrow_arrangements
WHERE (
    (status IN ('CREATED', 'AWAITING_PAYMENT') AND expires_at <= @now::timestamptz)
    OR (status = 'AWAITING_PAYMENT' AND auth_status = 'AUTHORIZED' AND auth_expires_at IS NOT NULL AND auth_expires_at <= @now::timestamptz)
)
ORDER BY expires_at ASC
LIMIT @batch_size;

-- name: CreateEscrowHold :one
INSERT INTO escrow_holds (
    escrow_id, source_account_id, wallet_id, amount, remaining_amount,
    currency, status, hold_tx_id, idempotency_key
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
RETURNING *;

-- name: GetEscrowHoldByKey :one
SELECT * FROM escrow_holds
WHERE escrow_id = $1 AND idempotency_key = $2;

-- name: LockEscrowHolds :many
SELECT * FROM escrow_holds
WHERE escrow_id = $1 AND remaining_amount > 0
ORDER BY created_at ASC
FOR UPDATE;

-- name: ListEscrowHolds :many
SELECT * FROM escrow_holds
WHERE escrow_id = $1
ORDER BY created_at ASC;

-- name: UpdateEscrowHoldRemaining :one
UPDATE escrow_holds
SET remaining_amount = @remaining_amount,
    status = @status,
    updated_at = now()
WHERE id = @id
RETURNING *;

-- name: CreateEscrowRelease :one
INSERT INTO escrow_releases (
    escrow_id, merchant_id, amount, platform_fee_amount, distributable_amount,
    currency, release_type, status, split_config_id, split_config_version,
    ledger_tx_id, actor_type, actor_id, reason, idempotency_key, completed_at
)
VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8, $9, $10,
    $11, $12, $13, $14, $15, $16
)
RETURNING *;

-- name: GetEscrowReleaseByKey :one
SELECT * FROM escrow_releases
WHERE escrow_id = $1 AND idempotency_key = $2;

-- name: ListEscrowReleases :many
SELECT * FROM escrow_releases
WHERE escrow_id = $1
ORDER BY created_at ASC;

-- name: CreateEscrowRefund :one
INSERT INTO escrow_refunds (
    escrow_id, merchant_id, payment_id, amount, currency,
    refund_type, destination_type, destination_wallet_id,
    provider_code, status, reserve_tx_id, settle_tx_id,
    next_attempt_at, actor_type, actor_id, reason, idempotency_key, completed_at
)
VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8,
    $9, $10, $11, $12,
    $13, $14, $15, $16, $17, $18
)
RETURNING *;

-- name: GetEscrowRefundByID :one
SELECT * FROM escrow_refunds
WHERE id = $1;

-- name: LockEscrowRefundByID :one
SELECT * FROM escrow_refunds
WHERE id = $1
FOR UPDATE;

-- name: GetEscrowRefundByKey :one
SELECT * FROM escrow_refunds
WHERE escrow_id = $1 AND idempotency_key = $2;

-- name: ListEscrowRefunds :many
SELECT * FROM escrow_refunds
WHERE escrow_id = $1
ORDER BY created_at ASC;

-- name: UpdateEscrowRefundState :one
UPDATE escrow_refunds
SET status = @status,
    provider_refund_ref = CASE WHEN @provider_refund_ref::text <> '' THEN @provider_refund_ref::text ELSE provider_refund_ref END,
    settle_tx_id = COALESCE(@settle_tx_id, settle_tx_id),
    failure_code = @failure_code,
    failure_reason = @failure_reason,
    lease_owner = '',
    lease_expires_at = NULL,
    next_attempt_at = @next_attempt_at,
    attempt_count = @attempt_count,
    completed_at = @completed_at,
    updated_at = now()
WHERE id = @id AND fencing_token = @fencing_token
RETURNING *;

-- name: ClaimDueEscrowRefunds :many
WITH picked AS (
    SELECT id
    FROM escrow_refunds
    WHERE status IN ('PENDING', 'UNKNOWN', 'REQUIRES_RECONCILIATION')
      AND destination_type = 'provider_refund'
      AND (next_attempt_at IS NULL OR next_attempt_at <= @now::timestamptz)
    ORDER BY created_at ASC, id ASC
    FOR UPDATE SKIP LOCKED
    LIMIT @batch_size
)
UPDATE escrow_refunds r
SET status = CASE WHEN r.status = 'PENDING' THEN 'PROCESSING' ELSE r.status END,
    lease_owner = @lease_owner,
    lease_expires_at = @lease_expires_at,
    fencing_token = r.fencing_token + 1,
    updated_at = now()
FROM picked
WHERE r.id = picked.id
RETURNING r.*;

-- name: InsertSplitAllocation :one
INSERT INTO split_allocations (
    escrow_id, escrow_release_id, payment_id, merchant_id,
    split_config_id, split_config_version, beneficiary_id,
    beneficiary_type, settlement_mode, target_wallet_id,
    allocation_type, allocation_value, amount, currency,
    priority, is_remainder, rule_snapshot
)
VALUES (
    $1, $2, $3, $4,
    $5, $6, $7,
    $8, $9, $10,
    $11, $12, $13, $14,
    $15, $16, $17
)
RETURNING *;

-- name: ListSplitAllocationsByRelease :many
SELECT * FROM split_allocations
WHERE escrow_release_id = $1
ORDER BY priority ASC, created_at ASC;

-- name: ListSplitAllocationsByEscrow :many
SELECT * FROM split_allocations
WHERE escrow_id = $1
ORDER BY created_at ASC, priority ASC;

-- name: ListSplitAllocationsByPayment :many
SELECT * FROM split_allocations
WHERE payment_id = $1
ORDER BY priority ASC, created_at ASC;

-- name: CreatePayoutInstruction :one
INSERT INTO payout_instructions (
    escrow_id, escrow_release_id, split_allocation_id, merchant_id, beneficiary_id,
    settlement_mode, wallet_id, provider_code, provider_beneficiary_ref, payout_method,
    amount, currency, status, idempotency_key, reserve_tx_id, settlement_tx_id,
    next_attempt_at, completed_at
)
VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8, $9, $10,
    $11, $12, $13, $14, $15, $16,
    $17, $18
)
RETURNING *;

-- name: GetPayoutInstructionByID :one
SELECT * FROM payout_instructions
WHERE id = $1;

-- name: LockPayoutInstructionByID :one
SELECT * FROM payout_instructions
WHERE id = $1
FOR UPDATE;

-- name: LockPayoutInstructionByProviderRef :one
SELECT * FROM payout_instructions
WHERE provider_code = $1 AND provider_payout_ref = $2
FOR UPDATE;

-- name: ListPayoutInstructions :many
SELECT * FROM payout_instructions
WHERE (@has_merchant::boolean = false OR merchant_id = @merchant_id::uuid)
  AND (@has_escrow::boolean = false OR escrow_id = @escrow_id::uuid)
  AND (@has_beneficiary::boolean = false OR beneficiary_id = @beneficiary_id::uuid)
  AND (@status::text = '' OR status = @status::text)
ORDER BY created_at DESC, id DESC
LIMIT @page_size;

-- name: ClaimDuePayoutInstructions :many
WITH picked AS (
    SELECT id
    FROM payout_instructions
    WHERE settlement_mode = 'provider_payout'
      AND status IN ('QUEUED', 'FAILED', 'UNKNOWN', 'REQUIRES_RECONCILIATION')
      AND approval_request_id IS NULL
      AND attempt_count < max_attempts
      AND (next_attempt_at IS NULL OR next_attempt_at <= @now::timestamptz)
    ORDER BY next_attempt_at ASC NULLS FIRST, created_at ASC, id ASC
    FOR UPDATE SKIP LOCKED
    LIMIT @batch_size
)
UPDATE payout_instructions p
SET status = CASE WHEN p.status IN ('QUEUED', 'FAILED') THEN 'PROCESSING' ELSE p.status END,
    lease_owner = @lease_owner,
    lease_expires_at = @lease_expires_at,
    fencing_token = p.fencing_token + 1,
    updated_at = now()
FROM picked
WHERE p.id = picked.id
RETURNING p.*;

-- name: ClaimPayoutInstructionByID :one
UPDATE payout_instructions
SET status = CASE WHEN status IN ('NOT_STARTED', 'QUEUED', 'FAILED') THEN 'PROCESSING' ELSE status END,
    lease_owner = @lease_owner,
    lease_expires_at = @lease_expires_at,
    fencing_token = fencing_token + 1,
    updated_at = now()
WHERE id = @id
  AND settlement_mode = 'provider_payout'
  AND status IN ('NOT_STARTED', 'QUEUED', 'FAILED', 'UNKNOWN', 'REQUIRES_RECONCILIATION', 'PENDING')
  AND NOT (status = 'NOT_STARTED' AND approval_request_id IS NOT NULL)
  AND (lease_expires_at IS NULL OR lease_expires_at <= @now::timestamptz)
RETURNING *;

-- name: SetPayoutApprovalGate :one
UPDATE payout_instructions
SET approval_request_id = $2,
    status = 'NOT_STARTED',
    updated_at = now()
WHERE id = $1
RETURNING *;

-- name: ReleasePayoutApprovalGate :one
UPDATE payout_instructions
SET status = 'QUEUED',
    next_attempt_at = now(),
    updated_at = now()
WHERE id = $1 AND status = 'NOT_STARTED'
RETURNING *;

-- name: RecoverExpiredPayoutLeases :many
UPDATE payout_instructions
SET status = CASE
        WHEN attempt_count > 0 AND provider_payout_ref <> '' THEN 'UNKNOWN'
        WHEN attempt_count > 0 THEN 'UNKNOWN'
        ELSE 'QUEUED'
    END,
    lease_owner = '',
    lease_expires_at = NULL,
    next_attempt_at = @now::timestamptz,
    fencing_token = fencing_token + 1,
    failure_code = CASE WHEN failure_code = '' THEN 'lease_expired' ELSE failure_code END,
    failure_reason = CASE WHEN failure_reason = '' THEN 'worker lease expired prior to completion; requires safe status verification' ELSE failure_reason END,
    updated_at = now()
WHERE status = 'PROCESSING'
  AND lease_expires_at IS NOT NULL
  AND lease_expires_at <= @now::timestamptz
RETURNING *;

-- name: UpdatePayoutInstructionWithFence :one
UPDATE payout_instructions
SET status = @status,
    provider_payout_ref = CASE WHEN @provider_payout_ref::text <> '' THEN @provider_payout_ref::text ELSE provider_payout_ref END,
    settlement_tx_id = COALESCE(@settlement_tx_id, settlement_tx_id),
    reversal_tx_id = COALESCE(@reversal_tx_id, reversal_tx_id),
    attempt_count = @attempt_count,
    next_attempt_at = @next_attempt_at,
    lease_owner = '',
    lease_expires_at = NULL,
    failure_code = @failure_code,
    failure_reason = @failure_reason,
    safe_metadata = COALESCE(@safe_metadata, safe_metadata),
    completed_at = COALESCE(@completed_at, completed_at),
    updated_at = now()
WHERE id = @id AND fencing_token = @fencing_token
RETURNING *;

-- name: RequestPayoutRetry :one
UPDATE payout_instructions
SET status = CASE
        WHEN status = 'FAILED' THEN 'QUEUED'
        ELSE status
    END,
    next_attempt_at = @now::timestamptz,
    lease_owner = '',
    lease_expires_at = NULL,
    fencing_token = fencing_token + 1,
    updated_at = now()
WHERE id = @id
  AND status IN ('FAILED', 'UNKNOWN', 'REQUIRES_RECONCILIATION')
RETURNING *;

-- name: InsertPayoutAttempt :one
INSERT INTO payout_attempts (
    payout_id, attempt_number, provider_code, operation, idempotency_key,
    provider_payout_ref, status, error_code, error_message,
    error_classification, response_metadata, latency_ms
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
RETURNING *;

-- name: ListPayoutAttempts :many
SELECT * FROM payout_attempts
WHERE payout_id = $1
ORDER BY id ASC;

-- name: InsertEscrowEvent :one
INSERT INTO escrow_events (
    escrow_id, merchant_id, event_type, from_status, to_status,
    actor_type, actor_id, reason, metadata, correlation_id
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
RETURNING *;

-- name: ListEscrowEvents :many
SELECT * FROM escrow_events
WHERE escrow_id = $1
ORDER BY id ASC;

-- name: CreateEscrowPayment :one
INSERT INTO payments (
    payment_link_id, checkout_session_id, escrow_id, merchant_id, merchant_wallet_id,
    customer_id, payer_wallet_id, amount, currency, payment_method,
    provider, idempotency_key, status, region, routing_decision_id, trace_context
)
VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8, $9, $10,
    $11, $12, $13, $14, $15, $16
)
RETURNING *;

-- name: GetPaymentByEscrowOpenOrSucceeded :one
SELECT * FROM payments
WHERE escrow_id = $1
  AND status IN ('CREATED', 'PENDING', 'PROCESSING', 'SUCCEEDED')
ORDER BY created_at DESC
LIMIT 1;

-- name: GetEscrowSummaryMetrics :one
SELECT
    count(*)::bigint AS total_escrows,
    count(*) FILTER (WHERE status IN ('HELD', 'PARTIALLY_RELEASED', 'PARTIALLY_REFUNDED', 'DISPUTED', 'RELEASE_PENDING', 'REFUND_PENDING'))::bigint AS active_held_escrows,
    count(*) FILTER (WHERE status = 'DISPUTED')::bigint AS disputed_escrows,
    count(*) FILTER (WHERE status = 'RELEASED')::bigint AS released_escrows,
    count(*) FILTER (WHERE status = 'REFUNDED')::bigint AS refunded_escrows,
    coalesce(sum(funded_amount - released_amount - refunded_amount - pending_refund_amount) FILTER (WHERE status IN ('FUNDED', 'HELD', 'PARTIALLY_RELEASED', 'PARTIALLY_REFUNDED', 'DISPUTED', 'RELEASE_PENDING', 'REFUND_PENDING')), 0)::bigint AS total_held_minor
FROM escrow_arrangements
WHERE (@has_merchant::boolean = false OR merchant_id = @merchant_id::uuid)
  AND (@currency::text = '' OR currency = @currency::text);

-- name: GetWalletHeldBreakdown :one
SELECT
    coalesce((SELECT sum(h.amount) FROM holds h WHERE h.wallet_id = @wallet_id AND h.status = 'held'), 0)::bigint AS transfer_holds_minor,
    coalesce((SELECT sum(ea.funded_amount - ea.released_amount - ea.refunded_amount - ea.pending_refund_amount)
              FROM escrow_arrangements ea
              WHERE ea.merchant_wallet_id = @wallet_id
                AND ea.status IN ('FUNDED', 'HELD', 'RELEASE_PENDING', 'PARTIALLY_RELEASED', 'REFUND_PENDING', 'PARTIALLY_REFUNDED', 'DISPUTED')), 0)::bigint AS escrow_held_minor,
    coalesce((SELECT sum(pi.amount)
              FROM payout_instructions pi
              WHERE (pi.wallet_id = @wallet_id OR pi.merchant_id = @owner_id)
                AND pi.settlement_mode = 'provider_payout'
                AND pi.status IN ('NOT_STARTED', 'QUEUED', 'PROCESSING', 'PENDING', 'FAILED', 'UNKNOWN', 'REQUIRES_RECONCILIATION')), 0)::bigint AS pending_payout_minor;
