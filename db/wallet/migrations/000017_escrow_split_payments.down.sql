BEGIN;

DROP TABLE IF EXISTS escrow_events;
DROP TABLE IF EXISTS payout_attempts;
DROP TABLE IF EXISTS payout_instructions;
DROP TABLE IF EXISTS split_allocations;
DROP TABLE IF EXISTS escrow_refunds;
DROP TABLE IF EXISTS escrow_releases;
DROP TABLE IF EXISTS escrow_holds;

DROP INDEX IF EXISTS payments_escrow_created_idx;
DROP INDEX IF EXISTS payments_escrow_active_or_succeeded_idx;
ALTER TABLE payments DROP CONSTRAINT IF EXISTS payments_origin_check;
ALTER TABLE payments DROP COLUMN IF EXISTS escrow_id;
ALTER TABLE payments ADD CONSTRAINT payments_origin_check
    CHECK (
        checkout_session_id IS NOT NULL
        OR (subscription_id IS NOT NULL AND billing_cycle_id IS NOT NULL AND invoice_id IS NOT NULL)
    );

DROP TABLE IF EXISTS escrow_arrangements;

ALTER TABLE payment_links
    DROP COLUMN IF EXISTS split_config_version,
    DROP COLUMN IF EXISTS split_config_id;

DROP TABLE IF EXISTS split_configuration_rules;
DROP TABLE IF EXISTS split_configuration_versions;
DROP TABLE IF EXISTS split_configurations;
DROP TABLE IF EXISTS beneficiaries;

ALTER TABLE providers
    DROP COLUMN IF EXISTS supports_payout_reversal,
    DROP COLUMN IF EXISTS supports_payout_status_lookup,
    DROP COLUMN IF EXISTS supports_payouts,
    DROP COLUMN IF EXISTS supports_managed_beneficiaries,
    DROP COLUMN IF EXISTS supports_split_settlement,
    DROP COLUMN IF EXISTS supports_partial_refunds,
    DROP COLUMN IF EXISTS supports_partial_capture,
    DROP COLUMN IF EXISTS supports_delayed_capture,
    DROP COLUMN IF EXISTS supports_authorization;

DELETE FROM accounts
WHERE kind = 'system'
  AND name IN ('escrow_clearing', 'escrow_holds', 'refund_liability', 'beneficiary_payable', 'escrow_fees');

COMMIT;
