-- DB-012 HOT / autovacuum tuning (docs/database-optimization/05-autovacuum-and-wal.md §4.1, §4.2, §4.10).
-- Apply with (after approval):
--   docker exec -i "$CID" psql -U arbitrage -d arbitrage -v ON_ERROR_STOP=1 -f - < scripts/db012_hot_autovacuum_tuning.sql
-- Idempotent: safe to re-run; every statement sets an absolute target value.
-- No restart required: per-table reloptions, autovacuum_naptime, autovacuum_work_mem and
-- autovacuum_vacuum_cost_limit are reload-only (doc §4.1, §4.2). pg_reload_conf() sends SIGHUP
-- to the postmaster; new autovacuum workers pick up the values without restart.
-- Note: ALTER SYSTEM writes postgresql.auto.conf inside the PGDATA volume (persists across restart).
-- Dependencies: DB-001 (memory headroom, autovacuum_work_mem 128MB kept if already set), DB-015 (measurement).
-- No secrets in this file. Do NOT run without approval; nothing here is a migration.

-- 1. Per-table reloptions: free space for HOT chains + faster vacuum/analyze reaction.
ALTER TABLE trader_registry SET (
    fillfactor = 90,
    autovacuum_vacuum_scale_factor = 0.05,
    autovacuum_analyze_scale_factor = 0.02,
    autovacuum_vacuum_cost_limit = 1000
);

ALTER TABLE trader_sync_state SET (
    fillfactor = 90,
    autovacuum_vacuum_scale_factor = 0.05,
    autovacuum_analyze_scale_factor = 0.02,
    autovacuum_vacuum_cost_limit = 1000
);

-- 2. Global autovacuum settings (reload-only).
ALTER SYSTEM SET autovacuum_naptime = '30s';
ALTER SYSTEM SET autovacuum_work_mem = '128MB';  -- keep 128MB if already set via DB-001
ALTER SYSTEM SET autovacuum_vacuum_cost_limit = 500;

-- 3. Reload configuration (no restart).
SELECT pg_reload_conf();

-- Verify (read-only):
--   SELECT relname, reloptions FROM pg_class WHERE relname IN ('trader_registry','trader_sync_state');
--   SELECT name, setting, pending_restart FROM pg_settings
--    WHERE name IN ('autovacuum_naptime','autovacuum_work_mem','autovacuum_vacuum_cost_limit');

-- ============================================================================
-- ROLLBACK (per doc §4.8 / §4.10; run only if regression observed):
-- ============================================================================
-- ALTER TABLE trader_registry RESET (
--     fillfactor,
--     autovacuum_vacuum_scale_factor,
--     autovacuum_analyze_scale_factor,
--     autovacuum_vacuum_cost_limit
-- );
-- ALTER TABLE trader_sync_state RESET (
--     fillfactor,
--     autovacuum_vacuum_scale_factor,
--     autovacuum_analyze_scale_factor,
--     autovacuum_vacuum_cost_limit
-- );
-- ALTER SYSTEM RESET autovacuum_naptime;
-- ALTER SYSTEM RESET autovacuum_work_mem;
-- ALTER SYSTEM RESET autovacuum_vacuum_cost_limit;
-- SELECT pg_reload_conf();
