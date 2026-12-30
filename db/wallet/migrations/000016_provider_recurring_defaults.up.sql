BEGIN;

-- Backfill recurring payment support on sandbox providers upgraded from Milestone 4.
-- Leaves sandbox_c disabled for capability-filtering tests while preserving future admin edits.
UPDATE providers
SET supports_recurring = true,
    capability_version = capability_version + 1,
    updated_at = now()
WHERE provider_code IN ('sandbox', 'sandbox_a', 'sandbox_b')
  AND supports_recurring = false;

COMMIT;
