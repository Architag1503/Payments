BEGIN;

DROP INDEX IF EXISTS payments_subscription_created_idx;
DROP INDEX IF EXISTS payments_cycle_active_or_succeeded_idx;

DELETE FROM provider_attempts
WHERE payment_id IN (SELECT id FROM payments WHERE checkout_session_id IS NULL);
DELETE FROM payment_state_events
WHERE payment_id IN (SELECT id FROM payments WHERE checkout_session_id IS NULL);
DELETE FROM routing_decisions
WHERE payment_id IN (SELECT id FROM payments WHERE checkout_session_id IS NULL);
DELETE FROM payments WHERE checkout_session_id IS NULL;

ALTER TABLE payments DROP CONSTRAINT IF EXISTS payments_origin_check;
ALTER TABLE payments
    DROP COLUMN IF EXISTS payment_authorization_id,
    DROP COLUMN IF EXISTS invoice_id,
    DROP COLUMN IF EXISTS billing_cycle_id,
    DROP COLUMN IF EXISTS subscription_id;

ALTER TABLE payments
    ALTER COLUMN payment_link_id SET NOT NULL,
    ALTER COLUMN checkout_session_id SET NOT NULL;

DROP TABLE IF EXISTS subscription_events;
DROP TABLE IF EXISTS billing_attempts;
DROP TABLE IF EXISTS invoice_line_items;
DROP TRIGGER IF EXISTS invoices_immutability_trg ON invoices;
DROP FUNCTION IF EXISTS enforce_invoice_immutability();
DROP TABLE IF EXISTS invoices;
DROP TABLE IF EXISTS invoice_sequences;
DROP TABLE IF EXISTS billing_jobs;
DROP TABLE IF EXISTS billing_cycles;
DROP TABLE IF EXISTS subscriptions;
DROP TABLE IF EXISTS retry_policies;
DROP TABLE IF EXISTS payment_authorizations;

ALTER TABLE subscription_plans DROP CONSTRAINT IF EXISTS subscription_plans_active_price_fk;
DROP TABLE IF EXISTS subscription_prices;
DROP TABLE IF EXISTS subscription_plans;

COMMIT;
