-- name: InsertProviderWebhookEvent :one
INSERT INTO provider_webhook_events (
    provider, provider_event_id, event_type, provider_reference,
    signature_verified, payload
)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (provider, provider_event_id) DO NOTHING
RETURNING *;

-- name: GetProviderWebhookByEventKey :one
SELECT * FROM provider_webhook_events
WHERE provider = $1 AND provider_event_id = $2;

-- name: GetProviderWebhookEventByID :one
SELECT * FROM provider_webhook_events
WHERE id = $1;

-- name: ClaimDueProviderWebhookEvents :many
UPDATE provider_webhook_events
SET status = 'processing',
    next_attempt_at = now() + interval '1 minute'
WHERE id IN (
    SELECT id FROM provider_webhook_events
    WHERE status IN ('received', 'retry') AND next_attempt_at <= now()
    ORDER BY next_attempt_at ASC
    LIMIT $1
    FOR UPDATE SKIP LOCKED
)
RETURNING *;

-- name: MarkProviderWebhookProcessed :exec
UPDATE provider_webhook_events
SET status = 'processed',
    last_error = '',
    processed_at = now()
WHERE id = $1;

-- name: ScheduleProviderWebhookRetry :exec
UPDATE provider_webhook_events
SET status = 'retry',
    retry_count = retry_count + 1,
    next_attempt_at = now() + make_interval(secs => @retry_in_seconds),
    last_error = @last_error
WHERE id = @id;

-- name: MarkProviderWebhookDeadLetter :exec
UPDATE provider_webhook_events
SET status = 'dead_letter',
    retry_count = retry_count + 1,
    last_error = @last_error
WHERE id = @id;

-- name: ListProviderWebhookEvents :many
SELECT * FROM provider_webhook_events
WHERE (@provider::text = '' OR provider = @provider::text)
  AND (@status::text = '' OR status = @status::text)
ORDER BY received_at DESC
LIMIT @page_size;

-- name: ReplayProviderWebhookEvent :one
UPDATE provider_webhook_events
SET status = 'received',
    retry_count = 0,
    next_attempt_at = now(),
    last_error = ''
WHERE id = $1
RETURNING *;
