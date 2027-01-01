BEGIN;

-- Inbound webhook events received from external payment providers (e.g. sandbox,
-- PSP gateways), persisted for signature auditing, deduplication, async retry,
-- and dead-letter visibility.
CREATE TABLE provider_webhook_events (
    id                 uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    provider           text        NOT NULL,
    provider_event_id  text        NOT NULL,
    event_type         text        NOT NULL,
    provider_reference text        NOT NULL DEFAULT '',
    signature_verified boolean     NOT NULL,
    payload            jsonb       NOT NULL,
    status             text        NOT NULL DEFAULT 'received'
                                   CHECK (status IN ('received', 'processing', 'retry', 'processed', 'dead_letter')),
    retry_count        integer     NOT NULL DEFAULT 0,
    max_retries        integer     NOT NULL DEFAULT 5,
    next_attempt_at    timestamptz NOT NULL DEFAULT now(),
    last_error         text        NOT NULL DEFAULT '',
    received_at        timestamptz NOT NULL DEFAULT now(),
    processed_at       timestamptz,
    UNIQUE (provider, provider_event_id)
);

CREATE INDEX provider_webhook_events_due_idx
    ON provider_webhook_events (next_attempt_at)
    WHERE status IN ('received', 'retry');

CREATE INDEX provider_webhook_events_provider_received_idx
    ON provider_webhook_events (provider, received_at DESC);

GRANT SELECT, INSERT, UPDATE, DELETE ON provider_webhook_events TO webhook_app;

COMMIT;
