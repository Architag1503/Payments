-- name: CreateAsset :one
INSERT INTO payment_assets (
    id, owner_id, category, resource_id, bucket, object_key, filename, content_type, size_bytes
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
RETURNING *;

-- name: GetAsset :one
SELECT * FROM payment_assets
WHERE id = $1 AND status <> 'deleted';

-- name: ListAssetsByResource :many
SELECT * FROM payment_assets
WHERE owner_id = $1 AND category = $2 AND resource_id = $3 AND status = 'ready'
ORDER BY created_at DESC
LIMIT $4;

-- name: MarkAssetReady :one
UPDATE payment_assets
SET status = 'ready', sha256 = $2, uploaded_at = now()
WHERE id = $1 AND owner_id = $3 AND status = 'pending'
RETURNING *;

-- name: MarkAssetFailed :exec
UPDATE payment_assets
SET status = 'failed'
WHERE id = $1 AND status = 'pending';

-- name: MarkAssetDeleted :one
UPDATE payment_assets
SET status = 'deleted', deleted_at = now()
WHERE id = $1 AND owner_id = $2 AND status <> 'deleted'
RETURNING *;
