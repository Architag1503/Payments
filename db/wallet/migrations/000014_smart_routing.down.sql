BEGIN;

DROP INDEX IF EXISTS provider_attempts_status_created_idx;
DROP INDEX IF EXISTS provider_attempts_provider_created_idx;

ALTER TABLE provider_attempts
    DROP COLUMN IF EXISTS completed_at,
    DROP COLUMN IF EXISTS started_at,
    DROP COLUMN IF EXISTS response_metadata,
    DROP COLUMN IF EXISTS error_classification,
    DROP COLUMN IF EXISTS request_fingerprint,
    DROP COLUMN IF EXISTS idempotency_key,
    DROP COLUMN IF EXISTS provider_account_id,
    DROP COLUMN IF EXISTS routing_decision_id;

UPDATE provider_attempts SET status = 'timeout' WHERE status = 'unknown';
ALTER TABLE provider_attempts DROP CONSTRAINT IF EXISTS provider_attempts_status_check;
ALTER TABLE provider_attempts ADD CONSTRAINT provider_attempts_status_check
    CHECK (status IN ('succeeded', 'pending', 'failed', 'timeout'));

ALTER TABLE payments
    DROP COLUMN IF EXISTS attempt_count,
    DROP COLUMN IF EXISTS routing_decision_id,
    DROP COLUMN IF EXISTS region;

DROP TABLE IF EXISTS audit_log;
DROP TABLE IF EXISTS provider_health_snapshots;
DROP TABLE IF EXISTS circuit_breaker_events;
DROP TABLE IF EXISTS provider_circuit_states;
DROP TABLE IF EXISTS routing_decisions;
DROP TABLE IF EXISTS routing_policy_versions;
DROP TABLE IF EXISTS routing_policies;
DROP TABLE IF EXISTS provider_fee_schedules;
DROP TABLE IF EXISTS provider_accounts;
DROP TABLE IF EXISTS providers;

UPDATE payments
SET payment_method = 'sandbox_card'
WHERE payment_method NOT IN ('paynest_wallet', 'sandbox_card', 'sandbox_upi');

ALTER TABLE payments DROP CONSTRAINT IF EXISTS payments_payment_method_check;
ALTER TABLE payments ADD CONSTRAINT payments_payment_method_check
    CHECK (payment_method IN ('paynest_wallet', 'sandbox_card', 'sandbox_upi'));

COMMIT;
