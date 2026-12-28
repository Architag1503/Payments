BEGIN;

UPDATE users
SET roles = array_remove(roles, 'admin')
WHERE 'admin' = ANY(roles);

ALTER TABLE users DROP CONSTRAINT IF EXISTS users_roles_check;
ALTER TABLE users ADD CONSTRAINT users_roles_check
    CHECK (roles <@ ARRAY['reviewer']);

COMMIT;
