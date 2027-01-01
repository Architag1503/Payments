BEGIN;

DROP TABLE IF EXISTS dispute_reconciliation_records;
DROP TABLE IF EXISTS dispute_notes;
DROP TABLE IF EXISTS dispute_financial_adjustments;
DROP TABLE IF EXISTS dispute_provider_events;
DROP TABLE IF EXISTS dispute_deadlines;
DROP TABLE IF EXISTS dispute_submissions;
DROP TABLE IF EXISTS dispute_submission_packages;
DROP TABLE IF EXISTS dispute_evidence_access_log;
DROP TABLE IF EXISTS dispute_evidence_versions;
DROP TABLE IF EXISTS dispute_evidence;
DROP TABLE IF EXISTS dispute_assignments;
DROP TABLE IF EXISTS dispute_history;
DROP TABLE IF EXISTS dispute_references;
DROP TABLE IF EXISTS disputes;
DROP TABLE IF EXISTS dispute_reason_mappings;

DO $$
DECLARE
    cname text;
BEGIN
    FOR cname IN
        SELECT conname
        FROM pg_constraint
        WHERE conrelid = 'approval_policies'::regclass
          AND contype = 'c'
          AND pg_get_constraintdef(oid) LIKE '%operation_type%'
    LOOP
        EXECUTE format('ALTER TABLE approval_policies DROP CONSTRAINT %I', cname);
    END LOOP;
END $$;

ALTER TABLE approval_policies
    ADD CONSTRAINT approval_policies_operation_type_check CHECK (operation_type IN (
        'escrow.release',
        'escrow.refund',
        'payout.initiate',
        'split_config.change',
        'payment.refund',
        'wallet.transfer',
        'subscription.plan_change',
        'subscription.cancel',
        'policy.activate'
    ));

ALTER TABLE providers
    DROP COLUMN IF EXISTS allows_late_evidence_submission,
    DROP COLUMN IF EXISTS supports_dispute_reconciliation,
    DROP COLUMN IF EXISTS supports_dispute_fee_info,
    DROP COLUMN IF EXISTS supports_dispute_outcome_events,
    DROP COLUMN IF EXISTS supports_dispute_withdrawal,
    DROP COLUMN IF EXISTS supports_evidence_submission_updates,
    DROP COLUMN IF EXISTS supports_evidence_file_uploads,
    DROP COLUMN IF EXISTS supports_evidence_submission,
    DROP COLUMN IF EXISTS supports_dispute_status_lookup,
    DROP COLUMN IF EXISTS supports_dispute_retrieval,
    DROP COLUMN IF EXISTS supports_dispute_notifications;

DELETE FROM accounts
WHERE kind = 'system'
  AND name IN ('dispute_withheld', 'chargeback_loss', 'dispute_fee_expense', 'dispute_recovered');

COMMIT;
