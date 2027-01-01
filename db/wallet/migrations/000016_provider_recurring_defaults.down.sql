BEGIN;

UPDATE providers
SET supports_recurring = false,
    capability_version = capability_version + 1,
    updated_at = now()
WHERE provider_code IN ('sandbox', 'sandbox_a', 'sandbox_b')
  AND supports_recurring = true;

COMMIT;
