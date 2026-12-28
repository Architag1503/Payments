BEGIN;

DROP TABLE IF EXISTS provider_attempts;
DROP TABLE IF EXISTS payment_state_events;
DROP TABLE IF EXISTS payments;
DROP TABLE IF EXISTS checkout_sessions;
DROP TABLE IF EXISTS payment_links;

COMMIT;
