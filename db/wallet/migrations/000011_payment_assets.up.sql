BEGIN;

-- Private payment asset metadata stored in PostgreSQL; bytes live in Neon
-- Object Storage under <category>/<resource_id>/<id><ext>.
CREATE TABLE payment_assets (
    id           uuid        PRIMARY KEY,
    owner_id     uuid        NOT NULL,
    category     text        NOT NULL CHECK (category IN (
                     'disputes', 'invoices', 'receipts', 'merchant-documents', 'attachments'
                 )),
    resource_id  text        NOT NULL,
    bucket       text        NOT NULL,
    object_key   text        NOT NULL UNIQUE,
    filename     text        NOT NULL,
    content_type text        NOT NULL,
    size_bytes   bigint      NOT NULL CHECK (size_bytes > 0),
    sha256       text        NOT NULL DEFAULT '',
    status       text        NOT NULL DEFAULT 'pending' CHECK (status IN (
                     'pending', 'ready', 'failed', 'deleted'
                 )),
    created_at   timestamptz NOT NULL DEFAULT now(),
    uploaded_at  timestamptz,
    deleted_at   timestamptz
);

CREATE INDEX payment_assets_owner_idx ON payment_assets (owner_id, created_at DESC)
    WHERE status <> 'deleted';
CREATE INDEX payment_assets_resource_idx ON payment_assets (category, resource_id, created_at DESC)
    WHERE status <> 'deleted';

COMMIT;
