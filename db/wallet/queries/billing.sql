-- name: CreateBillingCycleIdempotent :one
INSERT INTO billing_cycles (
    subscription_id, merchant_id, customer_id, cycle_key,
    period_start, period_end, billing_type, scheduled_at,
    status, max_attempts, idempotency_key
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
ON CONFLICT (subscription_id, period_start, period_end, billing_type) DO NOTHING
RETURNING *;

-- name: GetBillingCycleByID :one
SELECT * FROM billing_cycles
WHERE id = $1;

-- name: LockBillingCycleByID :one
SELECT * FROM billing_cycles
WHERE id = $1
FOR UPDATE;

-- name: GetBillingCycleByPeriod :one
SELECT * FROM billing_cycles
WHERE subscription_id = $1 AND period_start = $2 AND period_end = $3 AND billing_type = $4;

-- name: ListBillingCycles :many
SELECT * FROM billing_cycles
WHERE (@has_merchant::boolean = false OR merchant_id = @merchant_id::uuid)
  AND (@has_subscription::boolean = false OR subscription_id = @subscription_id::uuid)
  AND (@status::text = '' OR status = @status::text)
  AND (@has_from::boolean = false OR created_at >= @from_time::timestamptz)
  AND (@has_to::boolean = false OR created_at < @to_time::timestamptz)
  AND (
    @has_cursor::boolean = false
    OR (created_at, id) < (@cursor_created_at::timestamptz, @cursor_id::uuid)
  )
ORDER BY created_at DESC, id DESC
LIMIT @page_size;

-- name: UpdateBillingCycleReferences :one
UPDATE billing_cycles
SET status = @status,
    invoice_id = COALESCE(@invoice_id, invoice_id),
    payment_id = COALESCE(@payment_id, payment_id),
    attempt_count = @attempt_count,
    next_retry_at = @next_retry_at,
    last_error_class = @last_error_class,
    last_error_message = @last_error_message,
    completed_at = @completed_at,
    updated_at = now()
WHERE id = @id
RETURNING *;

-- name: CreateBillingJobIdempotent :one
INSERT INTO billing_jobs (
    billing_cycle_id, subscription_id, merchant_id, status, available_at
)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (billing_cycle_id) DO NOTHING
RETURNING *;

-- name: GetBillingJobByID :one
SELECT * FROM billing_jobs
WHERE id = $1;

-- name: LockBillingJobByID :one
SELECT * FROM billing_jobs
WHERE id = $1
FOR UPDATE;

-- name: LockBillingJobByCycleID :one
SELECT * FROM billing_jobs
WHERE billing_cycle_id = $1
FOR UPDATE;

-- name: ClaimDueBillingJobs :many
WITH picked AS (
    SELECT id
    FROM billing_jobs
    WHERE status IN ('QUEUED', 'WAITING_RETRY')
      AND available_at <= @now::timestamptz
    ORDER BY available_at ASC, id ASC
    FOR UPDATE SKIP LOCKED
    LIMIT @batch_size
)
UPDATE billing_jobs j
SET status = 'CLAIMED',
    lease_owner = @lease_owner,
    lease_expires_at = @lease_expires_at,
    fencing_token = j.fencing_token + 1,
    updated_at = now()
FROM picked
WHERE j.id = picked.id
RETURNING j.*;

-- name: RecoverExpiredBillingLeases :many
UPDATE billing_jobs
SET status = 'QUEUED',
    lease_owner = '',
    lease_expires_at = NULL,
    available_at = @now::timestamptz,
    last_error_classification = CASE WHEN last_error_classification = '' THEN 'lease_expired' ELSE last_error_classification END,
    last_error = CASE WHEN last_error = '' THEN 'worker lease expired prior to completion; reclaimed safely' ELSE last_error END,
    updated_at = now()
WHERE status = 'CLAIMED'
  AND lease_expires_at IS NOT NULL
  AND lease_expires_at <= @now::timestamptz
RETURNING *;

-- name: ListBillingJobs :many
SELECT * FROM billing_jobs
WHERE (@has_merchant::boolean = false OR merchant_id = @merchant_id::uuid)
  AND (@status::text = '' OR status = @status::text)
ORDER BY available_at ASC, id ASC
LIMIT @page_size;

-- name: ListAwaitingReconciliationJobs :many
SELECT * FROM billing_jobs
WHERE status = 'AWAITING_RECONCILIATION'
  AND available_at <= @now::timestamptz
ORDER BY available_at ASC, id ASC
LIMIT @batch_size;

-- name: UpdateBillingJobWithFence :one
UPDATE billing_jobs
SET status = @status,
    available_at = @available_at,
    lease_owner = '',
    lease_expires_at = NULL,
    attempts = @attempts,
    last_error_classification = @last_error_classification,
    last_error = @last_error,
    updated_at = now()
WHERE id = @id AND fencing_token = @fencing_token
RETURNING *;

-- name: ForceBillingJobStatus :one
UPDATE billing_jobs
SET status = @status,
    available_at = @available_at,
    lease_owner = @lease_owner,
    lease_expires_at = @lease_expires_at,
    fencing_token = fencing_token + @bump_fence::bigint,
    attempts = CASE WHEN @set_attempts::boolean THEN @attempts ELSE attempts END,
    last_error_classification = CASE WHEN @set_error::boolean THEN @last_error_classification ELSE last_error_classification END,
    last_error = CASE WHEN @set_error::boolean THEN @last_error ELSE last_error END,
    updated_at = now()
WHERE id = @id
RETURNING *;

-- name: CancelOpenJobsForSubscription :execrows
UPDATE billing_jobs
SET status = 'CANCELLED',
    lease_owner = '',
    lease_expires_at = NULL,
    updated_at = now()
WHERE subscription_id = $1
  AND status IN ('QUEUED', 'WAITING_RETRY');

-- name: NextInvoiceSequence :one
INSERT INTO invoice_sequences (merchant_id, last_seq)
VALUES ($1, 1)
ON CONFLICT (merchant_id) DO UPDATE
    SET last_seq = invoice_sequences.last_seq + 1
RETURNING last_seq;

-- name: CreateInvoice :one
INSERT INTO invoices (
    merchant_id, customer_id, subscription_id, billing_cycle_id, invoice_number,
    currency, subtotal_minor, discount_minor, tax_minor, total_minor,
    amount_paid_minor, amount_due_minor, status, plan_snapshot,
    issue_date, due_date, period_start, period_end
)
VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8, $9, $10,
    $11, $12, $13, $14,
    $15, $16, $17, $18
)
RETURNING *;

-- name: InsertInvoiceLineItem :one
INSERT INTO invoice_line_items (
    invoice_id, line_type, description, quantity, unit_amount_minor,
    subtotal_minor, discount_minor, tax_minor, total_minor, currency,
    period_start, period_end, metadata
)
VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8, $9, $10,
    $11, $12, $13
)
RETURNING *;

-- name: GetInvoiceByID :one
SELECT * FROM invoices
WHERE id = $1;

-- name: LockInvoiceByID :one
SELECT * FROM invoices
WHERE id = $1
FOR UPDATE;

-- name: GetInvoiceByBillingCycle :one
SELECT * FROM invoices
WHERE billing_cycle_id = $1;

-- name: ListInvoiceLineItems :many
SELECT * FROM invoice_line_items
WHERE invoice_id = $1
ORDER BY created_at ASC, id ASC;

-- name: ListInvoices :many
SELECT * FROM invoices
WHERE (@has_merchant::boolean = false OR merchant_id = @merchant_id::uuid)
  AND (@has_customer::boolean = false OR customer_id = @customer_id::uuid)
  AND (@has_subscription::boolean = false OR subscription_id = @subscription_id::uuid)
  AND (@status::text = '' OR status = @status::text)
  AND (@has_from::boolean = false OR issue_date >= @from_time::timestamptz)
  AND (@has_to::boolean = false OR issue_date < @to_time::timestamptz)
  AND (
    @has_cursor::boolean = false
    OR (created_at, id) < (@cursor_created_at::timestamptz, @cursor_id::uuid)
  )
ORDER BY created_at DESC, id DESC
LIMIT @page_size;

-- name: MarkInvoicePaid :one
UPDATE invoices
SET status = 'PAID',
    amount_paid_minor = total_minor,
    amount_due_minor = 0,
    paid_at = @paid_at,
    updated_at = now()
WHERE id = @id AND status IN ('DRAFT', 'OPEN', 'UNCOLLECTIBLE')
RETURNING *;

-- name: MarkInvoiceVoid :one
UPDATE invoices
SET status = 'VOID',
    amount_due_minor = 0,
    voided_at = @voided_at,
    void_reason = @void_reason,
    updated_at = now()
WHERE id = @id AND status IN ('DRAFT', 'OPEN', 'UNCOLLECTIBLE')
RETURNING *;

-- name: MarkInvoiceUncollectible :one
UPDATE invoices
SET status = 'UNCOLLECTIBLE',
    updated_at = now()
WHERE id = @id AND status = 'OPEN'
RETURNING *;

-- name: InsertBillingAttempt :one
INSERT INTO billing_attempts (
    billing_cycle_id, invoice_id, payment_id, attempt_number,
    authorization_id, provider_code, provider_reference, outcome,
    failure_classification, failure_code, failure_reason,
    idempotency_key, next_retry_at
)
VALUES (
    $1, $2, $3, $4,
    $5, $6, $7, $8,
    $9, $10, $11,
    $12, $13
)
RETURNING *;

-- name: ListBillingAttempts :many
SELECT * FROM billing_attempts
WHERE (@has_cycle::boolean = false OR billing_cycle_id = @billing_cycle_id::uuid)
  AND (@outcome::text = '' OR outcome = @outcome::text)
ORDER BY created_at DESC, attempt_number DESC
LIMIT @page_size;

-- name: ListMerchantBillingAttempts :many
SELECT ba.*
FROM billing_attempts ba
JOIN billing_cycles bc ON bc.id = ba.billing_cycle_id
WHERE (@has_merchant::boolean = false OR bc.merchant_id = @merchant_id::uuid)
  AND (@has_cycle::boolean = false OR ba.billing_cycle_id = @billing_cycle_id::uuid)
  AND (@outcome::text = '' OR ba.outcome = @outcome::text)
ORDER BY ba.created_at DESC, ba.attempt_number DESC
LIMIT @page_size;

-- name: CreateSubscriptionPayment :one
INSERT INTO payments (
    merchant_id, merchant_wallet_id, customer_id, payer_wallet_id,
    subscription_id, billing_cycle_id, invoice_id, payment_authorization_id,
    amount, currency, payment_method, provider, idempotency_key,
    status, region, routing_decision_id, trace_context
)
VALUES (
    $1, $2, $3, $4,
    $5, $6, $7, $8,
    $9, $10, $11, $12, $13,
    $14, $15, $16, $17
)
RETURNING *;

-- name: GetPaymentByBillingCycleOpenOrSucceeded :one
SELECT * FROM payments
WHERE billing_cycle_id = $1
  AND status IN ('CREATED', 'PENDING', 'PROCESSING', 'SUCCEEDED')
ORDER BY created_at DESC
LIMIT 1;

-- name: ListPaymentsByBillingCycle :many
SELECT * FROM payments
WHERE billing_cycle_id = $1
ORDER BY created_at ASC;

-- name: GetBillingSummaryMetrics :one
SELECT
    count(*)::bigint AS total_cycles,
    count(*) FILTER (WHERE status = 'SUCCEEDED')::bigint AS succeeded_cycles,
    count(*) FILTER (WHERE status = 'RETRY_SCHEDULED')::bigint AS retry_scheduled_cycles,
    count(*) FILTER (WHERE status = 'AMBIGUOUS_PENDING')::bigint AS ambiguous_cycles,
    count(*) FILTER (WHERE status = 'FAILED')::bigint AS failed_cycles,
    count(*) FILTER (WHERE status IN ('PENDING', 'INVOICED', 'PROCESSING'))::bigint AS in_progress_cycles
FROM billing_cycles
WHERE (@has_merchant::boolean = false OR merchant_id = @merchant_id::uuid);
