BEGIN;

DROP INDEX IF EXISTS payout_instructions_approval_idx;
ALTER TABLE payout_instructions DROP COLUMN IF EXISTS approval_request_id;

DROP TABLE IF EXISTS approval_audit_events;
DROP TABLE IF EXISTS approval_delegations;
DROP TABLE IF EXISTS approval_execution_records;
DROP TABLE IF EXISTS approval_decisions;
DROP TABLE IF EXISTS approval_stages;
DROP TABLE IF EXISTS approval_request_snapshots;
DROP TABLE IF EXISTS approval_requests;
DROP TABLE IF EXISTS approval_policy_stages;
DROP TABLE IF EXISTS approval_policy_versions;
DROP TABLE IF EXISTS approval_policies;
DROP TABLE IF EXISTS payment_refunds;
DROP TABLE IF EXISTS merchant_memberships;
DROP TABLE IF EXISTS merchant_controls;

COMMIT;
