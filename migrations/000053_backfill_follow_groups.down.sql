-- Data backfill only; membership/group creation is not reversible without
-- losing information about which rows were pre-existing vs. created here.
-- Intentionally a no-op so a rollback just clears the migration version.
SELECT 1;
