BEGIN;

-- Extend allowed RBAC roles to include platform administrators for routing,
-- provider, and circuit-breaker operations while preserving reviewer access.
ALTER TABLE users DROP CONSTRAINT IF EXISTS users_roles_check;
ALTER TABLE users ADD CONSTRAINT users_roles_check
    CHECK (roles <@ ARRAY['reviewer', 'admin']);

COMMIT;
