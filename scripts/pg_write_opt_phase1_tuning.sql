-- pg-write-optimization Phase 1 tuning (contract v1.0, decision D2).
-- Apply with:
--   docker exec -i "$CID" psql -U arbitrage -d arbitrage -v ON_ERROR_STOP=1 -f - < scripts/pg_write_opt_phase1_tuning.sql
-- Then restart the Swarm service once so shared_preload_libraries takes effect.
-- DANGER: do NOT run `docker restart <swarm-task-container>`: Swarm spawns a new task
-- while the old container restarts, producing two postmasters on the same PGDATA
-- (observed 2026-12-24, ~30s overlap). Use the orchestrator/Dokploy restart, e.g.
--   docker service update --force arbitrage-postgres-mpxl0x
-- then verify exactly one running task/postmaster before continuing.
-- Persisted in postgresql.auto.conf inside the PGDATA volume.
-- Rollback (per param, then restart):
--   ALTER SYSTEM RESET shared_buffers;  -- etc. for every param below.
-- Or: ALTER SYSTEM RESET ALL;  (resets all ALTER SYSTEM overrides) + restart.
-- No secrets in this file.

-- Memory / planner
ALTER SYSTEM SET shared_buffers = '2GB';
ALTER SYSTEM SET effective_cache_size = '5GB';
ALTER SYSTEM SET maintenance_work_mem = '512MB';
ALTER SYSTEM SET effective_io_concurrency = 200;
ALTER SYSTEM SET random_page_cost = 1.1;

-- WAL / checkpoints / background writer
ALTER SYSTEM SET wal_compression = 'zstd';
ALTER SYSTEM SET max_wal_size = '4GB';
ALTER SYSTEM SET min_wal_size = '1GB';
ALTER SYSTEM SET checkpoint_timeout = '15min';
ALTER SYSTEM SET wal_buffers = '16MB';
ALTER SYSTEM SET bgwriter_lru_maxpages = 400;
ALTER SYSTEM SET bgwriter_delay = '100ms';

-- Autovacuum
ALTER SYSTEM SET autovacuum_naptime = '30s';
ALTER SYSTEM SET autovacuum_vacuum_scale_factor = 0.05;
ALTER SYSTEM SET autovacuum_vacuum_cost_limit = 1500;

-- Session guard
ALTER SYSTEM SET idle_in_transaction_session_timeout = '60s';

-- Observability / profiling (shared_preload_libraries requires restart)
ALTER SYSTEM SET shared_preload_libraries = 'pg_stat_statements';
ALTER SYSTEM SET track_io_timing = on;
ALTER SYSTEM SET log_min_duration_statement = '500ms';
ALTER SYSTEM SET log_checkpoints = on;
ALTER SYSTEM SET log_lock_waits = on;

-- synchronous_commit stays ON (unchanged; no ALTER SYSTEM emitted).
