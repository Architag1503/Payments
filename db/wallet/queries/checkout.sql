-- name: CreatePaymentLink :one
INSERT INTO payment_links (
    public_id, merchant_id, merchant_wallet_id, title, description,
    amount, currency, allowed_methods, reusable, customer_email,
    customer_name, metadata, expires_at
)
VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8, $9, $10,
    $11, $12, $13
)
RETURNING *;

-- name: GetPaymentLinkByID :one
SELECT * FROM payment_links
WHERE id = $1;

-- name: GetPaymentLinkByPublicID :one
SELECT * FROM payment_links
WHERE public_id = $1;

-- name: LockPaymentLink :one
SELECT * FROM payment_links
WHERE id = $1
FOR UPDATE;

-- name: ListPaymentLinksByMerchant :many
SELECT * FROM payment_links
WHERE merchant_id = @merchant_id
  AND (@status::text = '' OR status = @status::text)
  AND (@currency::text = '' OR currency = @currency::text)
  AND (
    @has_cursor::boolean = false
    OR (created_at, id) < (@cursor_created_at::timestamptz, @cursor_id::uuid)
  )
ORDER BY created_at DESC, id DESC
LIMIT @page_size;

-- name: UpdatePaymentLinkMetadata :one
UPDATE payment_links
SET title = COALESCE(@title::text, title),
    description = COALESCE(@description::text, description),
    customer_email = COALESCE(@customer_email::text, customer_email),
    customer_name = COALESCE(@customer_name::text, customer_name),
    metadata = COALESCE(@metadata::jsonb, metadata),
    expires_at = COALESCE(@expires_at::timestamptz, expires_at),
    updated_at = now()
WHERE id = @id AND merchant_id = @merchant_id AND status = 'active'
RETURNING *;

-- name: DeactivatePaymentLink :one
UPDATE payment_links
SET status = 'deactivated',
    deactivated_at = now(),
    updated_at = now()
WHERE id = @id AND merchant_id = @merchant_id AND status = 'active'
RETURNING *;

-- name: MarkPaymentLinkCompleted :one
UPDATE payment_links
SET status = 'completed',
    updated_at = now()
WHERE id = @id AND status = 'active' AND reusable = false
RETURNING *;

-- name: ExpirePaymentLinkIfDue :one
UPDATE payment_links
SET status = 'expired',
    updated_at = now()
WHERE id = @id AND status = 'active' AND expires_at <= now()
RETURNING *;

-- name: ExpireDuePaymentLinks :many
UPDATE payment_links
SET status = 'expired',
    updated_at = now()
WHERE status = 'active' AND expires_at <= now()
RETURNING id, merchant_id, public_id;

-- name: CreateCheckoutSession :one
INSERT INTO checkout_sessions (
    payment_link_id, merchant_id, token_hash, customer_id,
    customer_email, customer_name, amount, currency, idempotency_key, expires_at
)
VALUES (
    $1, $2, $3, $4,
    $5, $6, $7, $8, $9, $10
)
ON CONFLICT (payment_link_id, idempotency_key) WHERE idempotency_key <> '' DO NOTHING
RETURNING *;

-- name: GetCheckoutSessionByID :one
SELECT * FROM checkout_sessions
WHERE id = $1;

-- name: GetCheckoutSessionByTokenHash :one
SELECT * FROM checkout_sessions
WHERE token_hash = $1;

-- name: GetCheckoutSessionByLinkAndKey :one
SELECT * FROM checkout_sessions
WHERE payment_link_id = $1 AND idempotency_key = $2;

-- name: LockCheckoutSession :one
SELECT * FROM checkout_sessions
WHERE id = $1
FOR UPDATE;

-- name: LockCheckoutSessionByTokenHash :one
SELECT * FROM checkout_sessions
WHERE token_hash = $1
FOR UPDATE;

-- name: MarkCheckoutSessionProcessing :one
UPDATE checkout_sessions
SET status = 'processing',
    customer_id = COALESCE(NULLIF(@customer_id::uuid, '00000000-0000-0000-0000-000000000000'::uuid), customer_id),
    customer_email = CASE WHEN @customer_email::text <> '' THEN @customer_email::text ELSE customer_email END,
    customer_name = CASE WHEN @customer_name::text <> '' THEN @customer_name::text ELSE customer_name END,
    selected_method = @selected_method,
    updated_at = now()
WHERE id = @id AND status IN ('open', 'processing')
RETURNING *;

-- name: ReopenCheckoutSession :one
UPDATE checkout_sessions
SET status = 'open',
    updated_at = now()
WHERE id = @id AND status = 'processing'
RETURNING *;

-- name: CompleteCheckoutSession :one
UPDATE checkout_sessions
SET status = 'completed',
    completed_at = now(),
    updated_at = now()
WHERE id = @id AND status IN ('open', 'processing')
RETURNING *;

-- name: CancelCheckoutSessionsByLink :execrows
UPDATE checkout_sessions
SET status = 'cancelled',
    updated_at = now()
WHERE payment_link_id = $1 AND status IN ('open', 'processing');

-- name: ExpireDueCheckoutSessions :many
UPDATE checkout_sessions
SET status = 'expired',
    updated_at = now()
WHERE status IN ('open', 'processing') AND expires_at <= now()
RETURNING id, payment_link_id, merchant_id;

-- name: CreatePayment :one
INSERT INTO payments (
    payment_link_id, checkout_session_id, merchant_id, merchant_wallet_id,
    customer_id, payer_wallet_id, amount, currency, payment_method,
    provider, idempotency_key, status, trace_context
)
VALUES (
    $1, $2, $3, $4,
    $5, $6, $7, $8, $9,
    $10, $11, $12, $13
)
RETURNING *;

-- name: GetPaymentByID :one
SELECT * FROM payments
WHERE id = $1;

-- name: LockPaymentByID :one
SELECT * FROM payments
WHERE id = $1
FOR UPDATE;

-- name: LockPaymentByProviderRef :one
SELECT * FROM payments
WHERE provider = $1 AND provider_reference = $2
FOR UPDATE;

-- name: UpdatePaymentPending :one
UPDATE payments
SET status = 'PENDING',
    provider_reference = @provider_reference,
    provider_action_url = @provider_action_url,
    updated_at = now()
WHERE id = @id AND status IN ('CREATED', 'PROCESSING')
RETURNING *;

-- name: UpdatePaymentProcessing :one
UPDATE payments
SET status = 'PROCESSING',
    provider_reference = CASE WHEN @provider_reference::text <> '' THEN @provider_reference::text ELSE provider_reference END,
    provider_action_url = CASE WHEN @provider_action_url::text <> '' THEN @provider_action_url::text ELSE provider_action_url END,
    updated_at = now()
WHERE id = @id AND status IN ('CREATED', 'PENDING')
RETURNING *;

-- name: SettlePaymentSucceeded :one
UPDATE payments
SET status = 'SUCCEEDED',
    provider_reference = CASE WHEN @provider_reference::text <> '' THEN @provider_reference::text ELSE provider_reference END,
    internal_transaction_id = @internal_transaction_id,
    failure_code = '',
    failure_reason = '',
    settled_at = now(),
    updated_at = now()
WHERE id = @id AND status IN ('CREATED', 'PENDING', 'PROCESSING')
RETURNING *;

-- name: MarkPaymentFailed :one
UPDATE payments
SET status = 'FAILED',
    provider_reference = CASE WHEN @provider_reference::text <> '' THEN @provider_reference::text ELSE provider_reference END,
    failure_code = @failure_code,
    failure_reason = @failure_reason,
    updated_at = now()
WHERE id = @id AND status IN ('CREATED', 'PENDING', 'PROCESSING')
RETURNING *;

-- name: MarkPaymentExpired :one
UPDATE payments
SET status = 'EXPIRED',
    failure_code = 'expired',
    failure_reason = @failure_reason,
    updated_at = now()
WHERE id = @id AND status IN ('CREATED', 'PENDING', 'PROCESSING')
RETURNING *;

-- name: MarkPaymentCancelled :one
UPDATE payments
SET status = 'CANCELLED',
    failure_code = 'cancelled',
    failure_reason = @failure_reason,
    updated_at = now()
WHERE id = @id AND status IN ('CREATED', 'PENDING')
RETURNING *;

-- name: AttachPaymentReceipt :one
UPDATE payments
SET receipt_asset_id = @receipt_asset_id,
    updated_at = now()
WHERE id = @id AND merchant_id = @merchant_id
RETURNING *;

-- name: ListPaymentsByLink :many
SELECT * FROM payments
WHERE payment_link_id = @payment_link_id AND merchant_id = @merchant_id
ORDER BY created_at DESC, id DESC
LIMIT @page_size;

-- name: GetLatestPaymentBySession :one
SELECT * FROM payments
WHERE checkout_session_id = $1
ORDER BY created_at DESC, id DESC
LIMIT 1;

-- name: ListMerchantPayments :many
SELECT * FROM payments
WHERE merchant_id = @merchant_id
  AND (@status::text = '' OR status = @status::text)
  AND (@currency::text = '' OR currency = @currency::text)
  AND (@payment_method::text = '' OR payment_method = @payment_method::text)
  AND (@has_link_filter::boolean = false OR payment_link_id = @payment_link_id::uuid)
  AND (@has_from::boolean = false OR created_at >= @from_time::timestamptz)
  AND (@has_to::boolean = false OR created_at < @to_time::timestamptz)
  AND (
    @has_cursor::boolean = false
    OR (created_at, id) < (@cursor_created_at::timestamptz, @cursor_id::uuid)
  )
ORDER BY created_at DESC, id DESC
LIMIT @page_size;

-- name: ListStaleOpenPayments :many
SELECT * FROM payments
WHERE status IN ('CREATED', 'PENDING', 'PROCESSING')
  AND updated_at < @older_than::timestamptz
ORDER BY updated_at ASC
LIMIT @batch_size;

-- name: InsertPaymentStateEvent :one
INSERT INTO payment_state_events (
    payment_id, from_state, to_state, actor_type, actor_id, reason, metadata
)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING *;

-- name: ListPaymentStateEvents :many
SELECT * FROM payment_state_events
WHERE payment_id = $1
ORDER BY id ASC;

-- name: InsertProviderAttempt :one
INSERT INTO provider_attempts (
    payment_id, provider, operation, attempt_number,
    request_reference, response_reference, status, error_code, error_message, latency_ms
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
RETURNING *;

-- name: ListProviderAttempts :many
SELECT * FROM provider_attempts
WHERE payment_id = $1
ORDER BY attempt_number ASC, id ASC;

-- name: GetMerchantPaymentCounts :one
SELECT
    count(*)::bigint AS total_payments,
    count(*) FILTER (WHERE status = 'SUCCEEDED')::bigint AS succeeded_count,
    count(*) FILTER (WHERE status = 'PENDING')::bigint AS pending_count,
    count(*) FILTER (WHERE status = 'PROCESSING')::bigint AS processing_count,
    count(*) FILTER (WHERE status = 'FAILED')::bigint AS failed_count,
    count(*) FILTER (WHERE status = 'EXPIRED')::bigint AS expired_count,
    count(*) FILTER (WHERE status = 'CANCELLED')::bigint AS cancelled_count
FROM payments
WHERE merchant_id = @merchant_id
  AND (@has_from::boolean = false OR created_at >= @from_time::timestamptz)
  AND (@has_to::boolean = false OR created_at < @to_time::timestamptz);

-- name: GetMerchantLinkCounts :one
SELECT
    count(*)::bigint AS total_links,
    count(*) FILTER (WHERE status = 'active')::bigint AS active_links,
    count(*) FILTER (WHERE status = 'completed')::bigint AS completed_links,
    count(*) FILTER (WHERE status = 'expired')::bigint AS expired_links,
    count(*) FILTER (WHERE status = 'deactivated')::bigint AS deactivated_links
FROM payment_links
WHERE merchant_id = @merchant_id;

-- name: GetMerchantCurrencySummary :many
SELECT
    currency,
    coalesce(sum(amount) FILTER (WHERE status = 'SUCCEEDED'), 0)::bigint AS succeeded_volume,
    count(*) FILTER (WHERE status = 'SUCCEEDED')::bigint AS succeeded_count,
    count(*) FILTER (WHERE status = 'FAILED')::bigint AS failed_count,
    count(*) FILTER (WHERE status IN ('CREATED', 'PENDING', 'PROCESSING'))::bigint AS open_count
FROM payments
WHERE merchant_id = @merchant_id
  AND (@has_from::boolean = false OR created_at >= @from_time::timestamptz)
  AND (@has_to::boolean = false OR created_at < @to_time::timestamptz)
GROUP BY currency
ORDER BY currency;

-- name: GetMerchantMethodBreakdown :many
SELECT
    payment_method,
    currency,
    coalesce(sum(amount) FILTER (WHERE status = 'SUCCEEDED'), 0)::bigint AS succeeded_volume,
    count(*) FILTER (WHERE status = 'SUCCEEDED')::bigint AS succeeded_count,
    count(*) FILTER (WHERE status = 'FAILED')::bigint AS failed_count
FROM payments
WHERE merchant_id = @merchant_id
  AND (@has_from::boolean = false OR created_at >= @from_time::timestamptz)
  AND (@has_to::boolean = false OR created_at < @to_time::timestamptz)
GROUP BY payment_method, currency
ORDER BY currency, payment_method;

-- name: GetMerchantDailyVolume :many
SELECT
    date_trunc('day', settled_at AT TIME ZONE 'UTC')::timestamptz AS day,
    currency,
    sum(amount)::bigint AS total_volume,
    count(*)::bigint AS payment_count
FROM payments
WHERE merchant_id = @merchant_id
  AND status = 'SUCCEEDED'
  AND (@has_from::boolean = false OR settled_at >= @from_time::timestamptz)
  AND (@has_to::boolean = false OR settled_at < @to_time::timestamptz)
GROUP BY 1, currency
ORDER BY 1 ASC, currency;
