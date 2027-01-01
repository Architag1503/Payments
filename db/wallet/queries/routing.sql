-- name: UpsertProvider :one
INSERT INTO providers (
    provider_code, display_name, enabled, environment, priority,
    supported_currencies, supported_methods, supported_regions,
    min_amount, max_amount, merchant_account_req,
    supports_refunds, supports_capture, supports_recurring,
    supports_authorization, supports_delayed_capture, supports_partial_capture,
    supports_partial_refunds, supports_split_settlement, supports_managed_beneficiaries,
    supports_payouts, supports_payout_status_lookup, supports_payout_reversal,
    supports_dispute_notifications, supports_dispute_retrieval, supports_dispute_status_lookup,
    supports_evidence_submission, supports_evidence_file_uploads, supports_evidence_submission_updates,
    supports_dispute_withdrawal, supports_dispute_outcome_events, supports_dispute_fee_info,
    supports_dispute_reconciliation, allows_late_evidence_submission,
    capacity_per_minute, restrictions, circuit_config
)
VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8,
    $9, $10, $11,
    $12, $13, $14,
    $15, $16, $17,
    $18, $19, $20,
    $21, $22, $23,
    $24, $25, $26,
    $27, $28, $29,
    $30, $31, $32,
    $33, $34,
    $35, $36, $37
)
ON CONFLICT (provider_code) DO NOTHING
RETURNING *;

-- name: GetProviderByCode :one
SELECT * FROM providers
WHERE provider_code = $1;

-- name: GetProviderByID :one
SELECT * FROM providers
WHERE id = $1;

-- name: ListProviders :many
SELECT * FROM providers
ORDER BY priority ASC, provider_code ASC;

-- name: SetProviderEnabled :one
UPDATE providers
SET enabled = @enabled,
    capability_version = capability_version + 1,
    updated_at = now()
WHERE provider_code = @provider_code
RETURNING *;

-- name: UpdateProviderCapabilities :one
UPDATE providers
SET display_name = COALESCE(NULLIF(@display_name::text, ''), display_name),
    priority = CASE WHEN @priority::integer > 0 THEN @priority::integer ELSE priority END,
    supported_currencies = @supported_currencies,
    supported_methods = @supported_methods,
    supported_regions = @supported_regions,
    min_amount = @min_amount,
    max_amount = @max_amount,
    merchant_account_req = @merchant_account_req,
    supports_refunds = @supports_refunds,
    supports_capture = @supports_capture,
    supports_recurring = @supports_recurring,
    supports_authorization = @supports_authorization,
    supports_delayed_capture = @supports_delayed_capture,
    supports_partial_capture = @supports_partial_capture,
    supports_partial_refunds = @supports_partial_refunds,
    supports_split_settlement = @supports_split_settlement,
    supports_managed_beneficiaries = @supports_managed_beneficiaries,
    supports_payouts = @supports_payouts,
    supports_payout_status_lookup = @supports_payout_status_lookup,
    supports_payout_reversal = @supports_payout_reversal,
    supports_dispute_notifications = @supports_dispute_notifications,
    supports_dispute_retrieval = @supports_dispute_retrieval,
    supports_dispute_status_lookup = @supports_dispute_status_lookup,
    supports_evidence_submission = @supports_evidence_submission,
    supports_evidence_file_uploads = @supports_evidence_file_uploads,
    supports_evidence_submission_updates = @supports_evidence_submission_updates,
    supports_dispute_withdrawal = @supports_dispute_withdrawal,
    supports_dispute_outcome_events = @supports_dispute_outcome_events,
    supports_dispute_fee_info = @supports_dispute_fee_info,
    supports_dispute_reconciliation = @supports_dispute_reconciliation,
    allows_late_evidence_submission = @allows_late_evidence_submission,
    capacity_per_minute = @capacity_per_minute,
    restrictions = @restrictions,
    capability_version = capability_version + 1,
    updated_at = now()
WHERE provider_code = @provider_code
RETURNING *;

-- name: UpdateProviderCircuitConfig :one
UPDATE providers
SET circuit_config = @circuit_config,
    capability_version = capability_version + 1,
    updated_at = now()
WHERE provider_code = @provider_code
RETURNING *;

-- name: UpsertProviderAccount :one
INSERT INTO provider_accounts (
    provider_id, merchant_id, external_account_ref, config_secret_ref,
    environment, status, weight_override, priority_override
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (provider_id, coalesce(merchant_id, '00000000-0000-0000-0000-000000000000'::uuid), environment)
DO UPDATE SET
    external_account_ref = EXCLUDED.external_account_ref,
    config_secret_ref = EXCLUDED.config_secret_ref,
    status = EXCLUDED.status,
    weight_override = EXCLUDED.weight_override,
    priority_override = EXCLUDED.priority_override,
    updated_at = now()
RETURNING *;

-- name: ListProviderAccountsForEnvironment :many
SELECT pa.*, p.provider_code
FROM provider_accounts pa
JOIN providers p ON p.id = pa.provider_id
WHERE pa.environment = @environment
  AND pa.status = 'active';

-- name: CreateFeeSchedule :one
INSERT INTO provider_fee_schedules (
    provider_id, currency, payment_method, percentage_bps, fixed_fee,
    version, active, effective_at, expires_at, created_by
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
RETURNING *;

-- name: DeactivateOldFeeSchedules :exec
UPDATE provider_fee_schedules
SET active = false
WHERE provider_id = $1 AND currency = $2 AND payment_method = $3 AND active = true;

-- name: GetNextFeeScheduleVersion :one
SELECT COALESCE(max(version), 0)::integer + 1 AS next_version
FROM provider_fee_schedules
WHERE provider_id = $1 AND currency = $2 AND payment_method = $3;

-- name: ListActiveFeeSchedules :many
SELECT fs.*, p.provider_code
FROM provider_fee_schedules fs
JOIN providers p ON p.id = fs.provider_id
WHERE fs.active = true
  AND fs.effective_at <= now()
  AND (fs.expires_at IS NULL OR fs.expires_at > now())
ORDER BY p.provider_code, fs.currency, fs.payment_method;

-- name: ListProviderFeeSchedules :many
SELECT fs.*, p.provider_code
FROM provider_fee_schedules fs
JOIN providers p ON p.id = fs.provider_id
WHERE p.provider_code = $1
ORDER BY fs.currency, fs.payment_method, fs.version DESC;

-- name: CreateRoutingPolicy :one
INSERT INTO routing_policies (
    name, scope, merchant_id, payment_method, currency, region,
    strategy, config, version, active, effective_at, created_by, updated_by
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 1, $9, $10, $11, $11)
RETURNING *;

-- name: GetRoutingPolicyByID :one
SELECT * FROM routing_policies
WHERE id = $1;

-- name: LockRoutingPolicyByID :one
SELECT * FROM routing_policies
WHERE id = $1
FOR UPDATE;

-- name: ListRoutingPolicies :many
SELECT * FROM routing_policies
WHERE (@has_merchant::boolean = false OR merchant_id = @merchant_id::uuid)
  AND (@scope::text = '' OR scope = @scope::text)
  AND (@active_only::boolean = false OR active = true)
ORDER BY updated_at DESC, id DESC
LIMIT @page_size;

-- name: UpdateRoutingPolicy :one
UPDATE routing_policies
SET name = COALESCE(NULLIF(@name::text, ''), name),
    strategy = COALESCE(NULLIF(@strategy::text, ''), strategy),
    config = COALESCE(@config::jsonb, config),
    version = version + 1,
    updated_by = @updated_by,
    updated_at = now()
WHERE id = @id
RETURNING *;

-- name: DeactivateScopeRoutingPolicies :exec
UPDATE routing_policies
SET active = false,
    updated_by = @updated_by,
    updated_at = now()
WHERE scope = @scope
  AND coalesce(merchant_id, '00000000-0000-0000-0000-000000000000'::uuid) = coalesce(@merchant_id::uuid, '00000000-0000-0000-0000-000000000000'::uuid)
  AND payment_method = @payment_method
  AND currency = @currency
  AND region = @region
  AND active = true
  AND id <> @exclude_id;

-- name: SetRoutingPolicyActive :one
UPDATE routing_policies
SET active = @active,
    version = version + 1,
    updated_by = @updated_by,
    updated_at = now()
WHERE id = @id
RETURNING *;

-- name: InsertRoutingPolicyVersion :one
INSERT INTO routing_policy_versions (
    policy_id, version, scope, strategy, config, active, changed_by, change_reason
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
RETURNING *;

-- name: ListRoutingPolicyVersions :many
SELECT * FROM routing_policy_versions
WHERE policy_id = $1
ORDER BY version DESC;

-- name: ListActiveRoutingPolicies :many
SELECT * FROM routing_policies
WHERE active = true
  AND effective_at <= now()
  AND (merchant_id IS NULL OR merchant_id = @merchant_id::uuid);

-- name: InsertRoutingDecision :one
INSERT INTO routing_decisions (
    payment_id, merchant_id, policy_id, policy_version, strategy,
    selected_provider_code, selected_account_id, selection_reason,
    eligible_providers, ineligible_providers, provider_scores, metrics_snapshot,
    failover_from_attempt_id, correlation_id
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
RETURNING *;

-- name: GetRoutingDecisionByID :one
SELECT * FROM routing_decisions
WHERE id = $1;

-- name: ListRoutingDecisionsByPayment :many
SELECT * FROM routing_decisions
WHERE payment_id = $1
ORDER BY created_at ASC, id ASC;

-- name: ListRoutingDecisions :many
SELECT * FROM routing_decisions
WHERE (@has_merchant::boolean = false OR merchant_id = @merchant_id::uuid)
  AND (@provider_code::text = '' OR selected_provider_code = @provider_code::text)
  AND (@strategy::text = '' OR strategy = @strategy::text)
  AND (@has_from::boolean = false OR created_at >= @from_time::timestamptz)
  AND (@has_to::boolean = false OR created_at < @to_time::timestamptz)
  AND (
    @has_cursor::boolean = false
    OR (created_at, id) < (@cursor_created_at::timestamptz, @cursor_id::uuid)
  )
ORDER BY created_at DESC, id DESC
LIMIT @page_size;

-- name: UpdatePaymentRoutingSelection :one
UPDATE payments
SET provider = @provider,
    routing_decision_id = @routing_decision_id,
    attempt_count = attempt_count + @attempt_delta::integer,
    region = CASE WHEN @region::text <> '' THEN @region::text ELSE region END,
    updated_at = now()
WHERE id = @id
RETURNING *;

-- name: InsertRoutingProviderAttempt :one
INSERT INTO provider_attempts (
    payment_id, routing_decision_id, provider_account_id,
    provider, operation, attempt_number,
    request_reference, response_reference, status,
    error_code, error_message, error_classification,
    idempotency_key, request_fingerprint, response_metadata,
    latency_ms, started_at, completed_at
)
VALUES (
    $1, $2, $3,
    $4, $5, $6,
    $7, $8, $9,
    $10, $11, $12,
    $13, $14, $15,
    $16, $17, $18
)
RETURNING *;

-- name: ListProviderAttemptsByProvider :many
SELECT * FROM provider_attempts
WHERE provider = @provider
  AND (@status::text = '' OR status = @status::text)
  AND (@has_from::boolean = false OR created_at >= @from_time::timestamptz)
  AND (@has_to::boolean = false OR created_at < @to_time::timestamptz)
ORDER BY created_at DESC, id DESC
LIMIT @page_size;

-- name: ListAmbiguousProcessingPayments :many
SELECT p.*
FROM payments p
WHERE p.status = 'PROCESSING'
  AND p.payment_method <> 'paynest_wallet'
  AND EXISTS (
    SELECT 1 FROM provider_attempts pa
    WHERE pa.payment_id = p.id AND pa.status = 'unknown'
  )
ORDER BY p.updated_at ASC
LIMIT @batch_size;

-- name: UpsertCircuitState :one
INSERT INTO provider_circuit_states (
    provider_code, state, failure_count, consecutive_failures,
    half_open_probes, half_open_successes, opened_at, open_until,
    last_failure_at, last_success_at, last_failure_reason, updated_at
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, now())
ON CONFLICT (provider_code) DO UPDATE SET
    state = EXCLUDED.state,
    failure_count = EXCLUDED.failure_count,
    consecutive_failures = EXCLUDED.consecutive_failures,
    half_open_probes = EXCLUDED.half_open_probes,
    half_open_successes = EXCLUDED.half_open_successes,
    opened_at = EXCLUDED.opened_at,
    open_until = EXCLUDED.open_until,
    last_failure_at = COALESCE(EXCLUDED.last_failure_at, provider_circuit_states.last_failure_at),
    last_success_at = COALESCE(EXCLUDED.last_success_at, provider_circuit_states.last_success_at),
    last_failure_reason = CASE WHEN EXCLUDED.last_failure_reason <> '' THEN EXCLUDED.last_failure_reason ELSE provider_circuit_states.last_failure_reason END,
    updated_at = now()
RETURNING *;

-- name: GetCircuitState :one
SELECT * FROM provider_circuit_states
WHERE provider_code = $1;

-- name: ListCircuitStates :many
SELECT * FROM provider_circuit_states
ORDER BY provider_code ASC;

-- name: InsertCircuitBreakerEvent :one
INSERT INTO circuit_breaker_events (
    provider_code, previous_state, new_state, reason, failure_count, actor
)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING *;

-- name: ListCircuitBreakerEvents :many
SELECT * FROM circuit_breaker_events
WHERE provider_code = $1
ORDER BY id DESC
LIMIT @page_size;

-- name: AggregateProviderAttemptWindow :many
SELECT
    pa.provider AS provider_code,
    COALESCE(p.environment, 'sandbox') AS environment,
    pay.payment_method,
    pay.currency,
    count(*)::integer AS total_attempts,
    count(*) FILTER (WHERE pa.status = 'succeeded')::integer AS succeeded_attempts,
    count(*) FILTER (WHERE pa.status IN ('failed', 'timeout') AND pa.error_classification <> 'customer_declined' AND pa.error_classification <> 'invalid_request')::integer AS failed_attempts,
    count(*) FILTER (WHERE pa.error_classification = 'customer_declined')::integer AS declined_attempts,
    count(*) FILTER (WHERE pa.status = 'timeout')::integer AS timeout_attempts,
    count(*) FILTER (WHERE pa.status = 'unknown')::integer AS unknown_outcomes,
    count(*) FILTER (WHERE pa.error_classification = 'rate_limited')::integer AS rate_limited_attempts,
    COALESCE(percentile_disc(0.50) WITHIN GROUP (ORDER BY pa.latency_ms), 0)::integer AS p50_latency_ms,
    COALESCE(percentile_disc(0.95) WITHIN GROUP (ORDER BY pa.latency_ms), 0)::integer AS p95_latency_ms,
    COALESCE(percentile_disc(0.99) WITHIN GROUP (ORDER BY pa.latency_ms), 0)::integer AS p99_latency_ms,
    max(pa.created_at) FILTER (WHERE pa.status = 'succeeded') AS last_success_at,
    max(pa.created_at) FILTER (WHERE pa.status IN ('failed', 'timeout', 'unknown') AND pa.error_classification <> 'customer_declined') AS last_failure_at
FROM provider_attempts pa
JOIN payments pay ON pay.id = pa.payment_id
LEFT JOIN providers p ON p.provider_code = pa.provider
WHERE pa.created_at >= @since::timestamptz
GROUP BY pa.provider, COALESCE(p.environment, 'sandbox'), pay.payment_method, pay.currency;

-- name: UpsertProviderHealthSnapshot :one
INSERT INTO provider_health_snapshots (
    provider_code, environment, payment_method, currency, window_label,
    total_attempts, succeeded_attempts, failed_attempts, declined_attempts,
    timeout_attempts, unknown_outcomes, rate_limited_attempts,
    p50_latency_ms, p95_latency_ms, p99_latency_ms,
    last_success_at, last_failure_at, updated_at
)
VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8, $9,
    $10, $11, $12,
    $13, $14, $15,
    $16, $17, now()
)
ON CONFLICT (provider_code, environment, payment_method, currency, window_label) DO UPDATE SET
    total_attempts = EXCLUDED.total_attempts,
    succeeded_attempts = EXCLUDED.succeeded_attempts,
    failed_attempts = EXCLUDED.failed_attempts,
    declined_attempts = EXCLUDED.declined_attempts,
    timeout_attempts = EXCLUDED.timeout_attempts,
    unknown_outcomes = EXCLUDED.unknown_outcomes,
    rate_limited_attempts = EXCLUDED.rate_limited_attempts,
    p50_latency_ms = EXCLUDED.p50_latency_ms,
    p95_latency_ms = EXCLUDED.p95_latency_ms,
    p99_latency_ms = EXCLUDED.p99_latency_ms,
    last_success_at = EXCLUDED.last_success_at,
    last_failure_at = EXCLUDED.last_failure_at,
    updated_at = now()
RETURNING *;

-- name: ListProviderHealthSnapshots :many
SELECT * FROM provider_health_snapshots
WHERE (@provider_code::text = '' OR provider_code = @provider_code::text)
  AND (@window_label::text = '' OR window_label = @window_label::text)
  AND (@environment::text = '' OR environment = @environment::text)
ORDER BY provider_code ASC, window_label ASC, currency ASC, payment_method ASC;

-- name: GetRoutingDistributionAnalytics :many
SELECT
    strategy,
    selected_provider_code,
    count(*)::bigint AS decision_count
FROM routing_decisions
WHERE (@has_merchant::boolean = false OR merchant_id = @merchant_id::uuid)
  AND (@has_from::boolean = false OR created_at >= @from_time::timestamptz)
  AND (@has_to::boolean = false OR created_at < @to_time::timestamptz)
GROUP BY strategy, selected_provider_code
ORDER BY decision_count DESC, selected_provider_code ASC;

-- name: GetRoutingPolicyDistribution :many
SELECT
    selected_provider_code,
    count(*)::bigint AS decision_count
FROM routing_decisions
WHERE policy_id = @policy_id::uuid
  AND (@has_from::boolean = false OR created_at >= @from_time::timestamptz)
  AND (@has_to::boolean = false OR created_at < @to_time::timestamptz)
GROUP BY selected_provider_code
ORDER BY decision_count DESC, selected_provider_code ASC;

-- name: GetRoutingDecisionSummary :one
SELECT
    count(*)::bigint AS total_decisions,
    count(*) FILTER (WHERE failover_from_attempt_id IS NOT NULL)::bigint AS failover_decisions,
    count(*) FILTER (WHERE selected_provider_code = '')::bigint AS no_provider_decisions
FROM routing_decisions
WHERE (@has_merchant::boolean = false OR merchant_id = @merchant_id::uuid)
  AND (@has_from::boolean = false OR created_at >= @from_time::timestamptz)
  AND (@has_to::boolean = false OR created_at < @to_time::timestamptz);
