-- name: CreateSubscriptionPlan :one
INSERT INTO subscription_plans (
    merchant_id, merchant_wallet_id, name, description, status,
    billing_interval, interval_count, currency, amount_minor, trial_days,
    tax_mode, tax_config_ref, billing_settings, version
)
VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8, $9, $10,
    $11, $12, $13, 1
)
RETURNING *;

-- name: CreateSubscriptionPrice :one
INSERT INTO subscription_prices (
    plan_id, version, amount_minor, currency, billing_interval,
    interval_count, trial_days, effective_from, effective_until, status
)
VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8, $9, $10
)
RETURNING *;

-- name: SetPlanActivePriceVersion :one
UPDATE subscription_plans
SET active_price_version_id = @active_price_version_id,
    amount_minor = @amount_minor,
    billing_interval = @billing_interval,
    interval_count = @interval_count,
    trial_days = @trial_days,
    version = @version,
    updated_at = now()
WHERE id = @id AND merchant_id = @merchant_id
RETURNING *;

-- name: DeactivateOldPlanPrices :exec
UPDATE subscription_prices
SET status = 'inactive',
    effective_until = @effective_until
WHERE plan_id = @plan_id AND status = 'active' AND id <> @exclude_price_id;

-- name: GetSubscriptionPlanByID :one
SELECT * FROM subscription_plans
WHERE id = $1;

-- name: LockSubscriptionPlanByID :one
SELECT * FROM subscription_plans
WHERE id = $1 AND merchant_id = $2
FOR UPDATE;

-- name: GetSubscriptionPriceByID :one
SELECT * FROM subscription_prices
WHERE id = $1;

-- name: ListPlanPrices :many
SELECT * FROM subscription_prices
WHERE plan_id = $1
ORDER BY version DESC;

-- name: ListSubscriptionPlans :many
SELECT * FROM subscription_plans
WHERE merchant_id = @merchant_id
  AND (@status::text = '' OR status = @status::text)
  AND (@currency::text = '' OR currency = @currency::text)
  AND (
    @has_cursor::boolean = false
    OR (created_at, id) < (@cursor_created_at::timestamptz, @cursor_id::uuid)
  )
ORDER BY created_at DESC, id DESC
LIMIT @page_size;

-- name: UpdateSubscriptionPlanMetadata :one
UPDATE subscription_plans
SET name = COALESCE(NULLIF(@name::text, ''), name),
    description = CASE WHEN @set_description::boolean THEN @description::text ELSE description END,
    tax_mode = CASE WHEN @set_tax_mode::boolean THEN @tax_mode::text ELSE tax_mode END,
    tax_config_ref = CASE WHEN @set_tax_config_ref::boolean THEN @tax_config_ref::text ELSE tax_config_ref END,
    billing_settings = CASE WHEN @set_billing_settings::boolean THEN @billing_settings::jsonb ELSE billing_settings END,
    updated_at = now()
WHERE id = @id AND merchant_id = @merchant_id
RETURNING *;

-- name: SetSubscriptionPlanStatus :one
UPDATE subscription_plans
SET status = @status,
    updated_at = now()
WHERE id = @id AND merchant_id = @merchant_id
RETURNING *;

-- name: ArchivePlanPrices :exec
UPDATE subscription_prices
SET status = 'archived',
    effective_until = COALESCE(effective_until, @effective_until)
WHERE plan_id = @plan_id AND status = 'active';

-- name: CreatePaymentAuthorization :one
INSERT INTO payment_authorizations (
    merchant_id, customer_id, customer_email, payment_method,
    provider_code, provider_token_ref, wallet_id, currency,
    recurring_authorized, consent_scope, consent_given_at, status,
    expires_at, metadata
)
VALUES (
    $1, $2, $3, $4,
    $5, $6, $7, $8,
    $9, $10, $11, $12,
    $13, $14
)
RETURNING *;

-- name: GetPaymentAuthorizationByID :one
SELECT * FROM payment_authorizations
WHERE id = $1;

-- name: RevokePaymentAuthorization :one
UPDATE payment_authorizations
SET status = 'revoked',
    revoked_at = @revoked_at,
    updated_at = now()
WHERE id = @id AND (merchant_id = @caller_id OR customer_id = @caller_id)
RETURNING *;

-- name: ListPaymentAuthorizations :many
SELECT * FROM payment_authorizations
WHERE (@merchant_id::uuid = '00000000-0000-0000-0000-000000000000'::uuid OR merchant_id = @merchant_id::uuid)
  AND (@customer_id::uuid = '00000000-0000-0000-0000-000000000000'::uuid OR customer_id = @customer_id::uuid)
  AND (@status::text = '' OR status = @status::text)
ORDER BY created_at DESC, id DESC
LIMIT @page_size;

-- name: GetActiveRetryPolicy :one
SELECT * FROM retry_policies
WHERE active = true
  AND (
    (scope = 'merchant' AND merchant_id = @merchant_id)
    OR scope = 'platform_default'
  )
ORDER BY CASE WHEN scope = 'merchant' THEN 1 ELSE 2 END ASC, version DESC
LIMIT 1;

-- name: GetRetryPolicyByID :one
SELECT * FROM retry_policies
WHERE id = $1;

-- name: CreateRetryPolicy :one
INSERT INTO retry_policies (
    name, scope, merchant_id, retry_offsets_seconds, max_retries,
    grace_period_seconds, final_action, configuration, version, active
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
RETURNING *;

-- name: CreateSubscription :one
INSERT INTO subscriptions (
    merchant_id, merchant_wallet_id, customer_id, customer_email, customer_name,
    plan_id, price_version_id, status, currency, amount_minor,
    billing_interval, interval_count, billing_anchor_day, billing_anchor,
    current_period_start, current_period_end, next_billing_at,
    trial_start, trial_end, cancel_at_period_end,
    default_authorization_id, retry_policy_id, catchup_policy, proration_policy,
    idempotency_key
)
VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8, $9, $10,
    $11, $12, $13, $14,
    $15, $16, $17,
    $18, $19, $20,
    $21, $22, $23, $24,
    $25
)
RETURNING *;

-- name: GetSubscriptionByID :one
SELECT * FROM subscriptions
WHERE id = $1;

-- name: LockSubscriptionByID :one
SELECT * FROM subscriptions
WHERE id = $1
FOR UPDATE;

-- name: GetSubscriptionByIdemKey :one
SELECT * FROM subscriptions
WHERE merchant_id = $1 AND idempotency_key = $2;

-- name: ListSubscriptions :many
SELECT * FROM subscriptions
WHERE (@has_merchant::boolean = false OR merchant_id = @merchant_id::uuid)
  AND (@has_customer::boolean = false OR customer_id = @customer_id::uuid)
  AND (@has_plan::boolean = false OR plan_id = @plan_id::uuid)
  AND (@status::text = '' OR status = @status::text)
  AND (
    @has_cursor::boolean = false
    OR (created_at, id) < (@cursor_created_at::timestamptz, @cursor_id::uuid)
  )
ORDER BY created_at DESC, id DESC
LIMIT @page_size;

-- name: ListDueSubscriptions :many
SELECT * FROM subscriptions
WHERE status IN ('TRIALING', 'ACTIVE')
  AND next_billing_at IS NOT NULL
  AND next_billing_at <= @now::timestamptz
ORDER BY next_billing_at ASC, id ASC
LIMIT @batch_size;

-- name: UpdateSubscriptionBillingState :one
UPDATE subscriptions
SET status = @status,
    plan_id = @plan_id,
    price_version_id = @price_version_id,
    amount_minor = @amount_minor,
    billing_interval = @billing_interval,
    interval_count = @interval_count,
    current_period_start = @current_period_start,
    current_period_end = @current_period_end,
    next_billing_at = @next_billing_at,
    cancel_at_period_end = @cancel_at_period_end,
    cancelled_at = @cancelled_at,
    cancellation_reason = @cancellation_reason,
    paused_at = @paused_at,
    pause_reason = @pause_reason,
    default_authorization_id = @default_authorization_id,
    pending_plan_id = @pending_plan_id,
    pending_price_version_id = @pending_price_version_id,
    pending_change_effective_at = @pending_change_effective_at,
    version = version + 1,
    updated_at = now()
WHERE id = @id
RETURNING *;

-- name: InsertSubscriptionEvent :one
INSERT INTO subscription_events (
    subscription_id, merchant_id, event_type, from_status, to_status,
    actor_type, actor_id, reason, metadata, correlation_id
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
RETURNING *;

-- name: ListSubscriptionEvents :many
SELECT * FROM subscription_events
WHERE subscription_id = $1
ORDER BY id ASC;

-- name: GetMerchantSubscriptionCounts :one
SELECT
    count(*)::bigint AS total_subscriptions,
    count(*) FILTER (WHERE status = 'INCOMPLETE')::bigint AS incomplete_count,
    count(*) FILTER (WHERE status = 'TRIALING')::bigint AS trialing_count,
    count(*) FILTER (WHERE status = 'ACTIVE')::bigint AS active_count,
    count(*) FILTER (WHERE status = 'PAST_DUE')::bigint AS past_due_count,
    count(*) FILTER (WHERE status = 'PAUSED')::bigint AS paused_count,
    count(*) FILTER (WHERE status = 'CANCELLED')::bigint AS cancelled_count,
    count(*) FILTER (WHERE status = 'EXPIRED')::bigint AS expired_count,
    count(*) FILTER (WHERE status = 'UNPAID')::bigint AS unpaid_count
FROM subscriptions
WHERE merchant_id = @merchant_id;

-- name: GetMerchantActiveRecurringVolumeByCurrency :many
SELECT
    currency,
    billing_interval,
    interval_count,
    sum(amount_minor)::bigint AS total_plan_amount_minor,
    count(*)::bigint AS subscription_count
FROM subscriptions
WHERE merchant_id = @merchant_id
  AND status IN ('ACTIVE', 'TRIALING')
GROUP BY currency, billing_interval, interval_count
ORDER BY currency, billing_interval;
