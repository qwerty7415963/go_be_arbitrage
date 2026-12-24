-- pg-write-optimization read-only sampler (contract v1.0, D1).
-- Captures cumulative counters + a 60s rate sample. Uses session-local temp
-- tables only; does not modify production tables or reset statistics.
-- Run with:
--   docker exec -i "$CID" psql -U arbitrage -d arbitrage -v ON_ERROR_STOP=1 -f - < scripts/pg_write_opt_sampler.sql
-- Window length is controlled by \set sample_seconds (default 60).

\set sample_seconds 60

\echo '============================================================'
\echo 'SECTION 1: META + CURRENT SETTINGS'
\echo '============================================================'
SELECT now() AS sampled_at,
       pg_postmaster_start_time() AS postmaster_start,
       (SELECT stats_reset FROM pg_stat_wal) AS wal_stats_reset,
       version() AS pg_version;

SELECT extname, extversion FROM pg_extension ORDER BY extname;

SELECT name, setting, unit
FROM pg_settings
WHERE name IN (
  'shared_buffers','effective_cache_size','wal_compression','max_wal_size',
  'min_wal_size','checkpoint_timeout','wal_buffers','bgwriter_lru_maxpages',
  'bgwriter_delay','autovacuum_naptime','autovacuum_vacuum_scale_factor',
  'autovacuum_vacuum_cost_limit','maintenance_work_mem','effective_io_concurrency',
  'random_page_cost','idle_in_transaction_session_timeout','shared_preload_libraries',
  'track_io_timing','log_min_duration_statement','log_checkpoints','log_lock_waits',
  'synchronous_commit','work_mem'
)
ORDER BY name;

\echo '============================================================'
\echo 'SECTION 2: CUMULATIVE pg_stat_wal'
\echo '============================================================'
SELECT * FROM pg_stat_wal;

\echo '============================================================'
\echo 'SECTION 3: CUMULATIVE pg_stat_bgwriter (checkpointer + bgwriter)'
\echo '============================================================'
SELECT * FROM pg_stat_bgwriter;

\echo '============================================================'
\echo 'SECTION 4: pg_stat_database hit ratio'
\echo '============================================================'
SELECT datname, numbackends, xact_commit, xact_rollback,
       blks_read, blks_hit,
       CASE WHEN (blks_hit + blks_read) > 0
            THEN round((100.0 * blks_hit / (blks_hit + blks_read))::numeric, 4)
            ELSE NULL END AS hit_ratio_pct,
       tup_returned, tup_fetched, tup_inserted, tup_updated, tup_deleted,
       conflicts, temp_files, temp_bytes, deadlocks,
       stats_reset
FROM pg_stat_database
WHERE datname = 'arbitrage';

\echo '============================================================'
\echo 'SECTION 5: pg_stat_io summary (cumulative)'
\echo '============================================================'
SELECT backend_type, object, context,
       sum(reads) AS reads,
       round(sum(read_time)::numeric, 1) AS read_ms,
       sum(writes) AS writes, round(sum(write_time)::numeric, 1) AS write_ms,
       sum(writebacks) AS writebacks, sum(extends) AS extends,
       sum(hits) AS hits, sum(evictions) AS evictions,
       sum(reuses) AS reuses, sum(fsyncs) AS fsyncs,
       round(sum(fsync_time)::numeric, 1) AS fsync_ms
FROM pg_stat_io
GROUP BY backend_type, object, context
ORDER BY backend_type, object, context;

\echo '============================================================'
\echo 'SECTION 6: table/index sizes (hot tables + top relations)'
\echo '============================================================'
SELECT c.relname AS relation,
       pg_size_pretty(pg_relation_size(c.oid)) AS heap_size,
       pg_size_pretty(pg_indexes_size(c.oid)) AS index_size,
       pg_size_pretty(pg_total_relation_size(c.oid)) AS total_size,
       pg_total_relation_size(c.oid) AS total_bytes
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = 'public' AND c.relkind IN ('r','p')
ORDER BY pg_total_relation_size(c.oid) DESC
LIMIT 25;

SELECT c.relname AS hot_relation,
       pg_size_pretty(pg_relation_size(c.oid)) AS heap_size,
       pg_size_pretty(pg_indexes_size(c.oid)) AS index_size,
       pg_size_pretty(pg_total_relation_size(c.oid)) AS total_size,
       pg_total_relation_size(c.oid) AS total_bytes
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = 'public' AND c.relkind IN ('r','p')
  AND (c.relname LIKE 'trader_wallet_event%'
    OR c.relname LIKE 'trader_fill_buffer%'
    OR c.relname LIKE 'trader_equity_intraday%'
    OR c.relname LIKE 'trader_equity_daily%'
    OR c.relname LIKE 'trader_trades%'
    OR c.relname LIKE 'trader_sync_state%'
    OR c.relname LIKE 'trader_period_metrics%'
    OR c.relname LIKE 'mark_snapshot%'
    OR c.relname IN ('trader_registry'))
ORDER BY pg_total_relation_size(c.oid) DESC;

\echo '============================================================'
\echo 'SECTION 7: pg_stat_user_indexes for hot tables (sizes/scans)'
\echo '============================================================'
SELECT s.relname AS table_name, s.indexrelname AS index_name,
       pg_size_pretty(pg_relation_size(s.indexrelid)) AS index_size,
       pg_relation_size(s.indexrelid) AS index_bytes,
       s.idx_scan, s.idx_tup_read, s.idx_tup_fetch
FROM pg_stat_user_indexes s
WHERE s.relname LIKE 'trader_wallet_event%'
   OR s.relname LIKE 'trader_fill_buffer%'
   OR s.relname LIKE 'trader_equity_intraday%'
   OR s.relname LIKE 'trader_equity_daily%'
   OR s.relname LIKE 'trader_trades%'
   OR s.relname LIKE 'trader_sync_state%'
   OR s.relname LIKE 'trader_period_metrics%'
   OR s.relname LIKE 'mark_snapshot%'
   OR s.relname IN ('trader_registry')
ORDER BY s.relname, s.indexrelname;

\echo '============================================================'
\echo 'SECTION 8: active counts (mark_snapshot, trader_registry)'
\echo '============================================================'
SELECT count(*) AS mark_snapshot_total,
       count(*) FILTER (WHERE at > now() - interval '1 minute') AS mark_snapshot_active_1m,
       count(*) FILTER (WHERE at > now() - interval '5 minutes') AS mark_snapshot_active_5m,
       max(at) AS mark_snapshot_max_at
FROM mark_snapshot;

SELECT status, count(*) FROM trader_registry GROUP BY status ORDER BY status;

SELECT count(*) AS registry_total,
       count(*) FILTER (WHERE status = 'active') AS registry_status_active,
       count(*) FILTER (WHERE last_seen_at > now() - interval '1 minute') AS registry_seen_1m,
       count(*) FILTER (WHERE last_seen_at > now() - interval '10 minutes') AS registry_seen_10m,
       count(*) FILTER (WHERE last_seen_at > now() - interval '1 hour') AS registry_seen_1h,
       count(*) FILTER (WHERE last_seen_at > now() - interval '24 hours') AS registry_seen_24h,
       count(*) FILTER (WHERE last_trade_at > now() - interval '24 hours') AS registry_traded_24h
FROM trader_registry;

\echo '============================================================'
\echo 'SECTION 9: pg_stat_activity waits (arbitrage db)'
\echo '============================================================'
SELECT state, wait_event_type, wait_event, count(*) AS sessions,
       max(extract(epoch FROM now() - state_change))::int AS max_state_seconds
FROM pg_stat_activity
WHERE datname = 'arbitrage'
GROUP BY state, wait_event_type, wait_event
ORDER BY sessions DESC;

SELECT count(*) AS total_sessions,
       count(*) FILTER (WHERE state = 'active') AS active_sessions,
       count(*) FILTER (WHERE state = 'idle in transaction') AS idle_in_tx,
       count(*) FILTER (WHERE wait_event_type = 'Lock') AS lock_waiters,
       count(*) FILTER (WHERE wait_event_type = 'IO' AND wait_event = 'WALSync') AS walsync_waiters
FROM pg_stat_activity
WHERE datname = 'arbitrage';

\echo '============================================================'
\echo 'SECTION 10: 60s RATE SAMPLE (session-local temp snapshots)'
\echo '============================================================'
CREATE TEMP TABLE snap_wal AS SELECT * FROM pg_stat_wal;
CREATE TEMP TABLE snap_bg AS SELECT * FROM pg_stat_bgwriter;
CREATE TEMP TABLE snap_db AS SELECT * FROM pg_stat_database WHERE datname = 'arbitrage';
CREATE TEMP TABLE snap_io AS
  SELECT backend_type, object, context, reads, read_time, writes, write_time,
         writebacks, extends, hits, evictions, reuses, fsyncs, fsync_time
  FROM pg_stat_io;
CREATE TEMP TABLE snap_tables AS
  SELECT relid, schemaname, relname, seq_scan, seq_tup_read, idx_scan, idx_tup_fetch,
         n_tup_ins, n_tup_upd, n_tup_del, n_tup_hot_upd, n_live_tup, n_dead_tup,
         autovacuum_count, autoanalyze_count
  FROM pg_stat_user_tables;
CREATE TEMP TABLE snap_idx AS
  SELECT indexrelid, relname AS table_name, indexrelname AS index_name,
         idx_scan, idx_tup_read, idx_tup_fetch
  FROM pg_stat_user_indexes;

CREATE TEMP TABLE snap_meta AS SELECT clock_timestamp() AS t0;
SELECT pg_sleep(:sample_seconds);
ALTER TABLE snap_meta ADD COLUMN t1 timestamptz;
UPDATE snap_meta SET t1 = clock_timestamp();

SELECT t0 AS rate_window_start, t1 AS rate_window_end,
       round(extract(epoch FROM t1 - t0)::numeric, 2) AS elapsed_seconds
FROM snap_meta;

\echo '--- 60s delta: pg_stat_wal (totals + per second) ---'
SELECT (w.wal_records - s.wal_records) AS wal_records_delta,
       round((w.wal_records - s.wal_records) / extract(epoch FROM m.t1 - m.t0), 1) AS wal_records_per_s,
       (w.wal_fpi - s.wal_fpi) AS wal_fpi_delta,
       round((w.wal_fpi - s.wal_fpi) / extract(epoch FROM m.t1 - m.t0), 2) AS wal_fpi_per_s,
       (w.wal_bytes - s.wal_bytes) AS wal_bytes_delta,
       round((w.wal_bytes - s.wal_bytes) / extract(epoch FROM m.t1 - m.t0) / 1024 / 1024, 1) AS wal_mb_per_s,
       (w.wal_buffers_full - s.wal_buffers_full) AS wal_buffers_full_delta,
       (w.wal_write - s.wal_write) AS wal_write_delta,
       round((w.wal_write - s.wal_write) / extract(epoch FROM m.t1 - m.t0), 1) AS wal_write_per_s,
       (w.wal_sync - s.wal_sync) AS wal_sync_delta,
       round((w.wal_sync - s.wal_sync) / extract(epoch FROM m.t1 - m.t0), 1) AS wal_sync_per_s
FROM pg_stat_wal w, snap_wal s, snap_meta m;

\echo '--- 60s delta: pg_stat_bgwriter ---'
SELECT (b.buffers_backend - s.buffers_backend) AS buffers_backend_delta,
       round((b.buffers_backend - s.buffers_backend) / extract(epoch FROM m.t1 - m.t0), 1) AS buffers_backend_per_s,
       (b.buffers_clean - s.buffers_clean) AS buffers_clean_delta,
       (b.buffers_checkpoint - s.buffers_checkpoint) AS buffers_checkpoint_delta,
       (b.buffers_alloc - s.buffers_alloc) AS buffers_alloc_delta,
       round((b.buffers_alloc - s.buffers_alloc) / extract(epoch FROM m.t1 - m.t0), 1) AS buffers_alloc_per_s,
       (b.maxwritten_clean - s.maxwritten_clean) AS maxwritten_clean_delta,
       (b.checkpoints_timed - s.checkpoints_timed) AS checkpoints_timed_delta,
       (b.checkpoints_req - s.checkpoints_req) AS checkpoints_req_delta
FROM pg_stat_bgwriter b, snap_bg s, snap_meta m;

\echo '--- 60s delta: pg_stat_database (arbitrage) ---'
SELECT (d.xact_commit - s.xact_commit) AS xact_commit_delta,
       round((d.xact_commit - s.xact_commit) / extract(epoch FROM m.t1 - m.t0), 1) AS commits_per_s,
       (d.xact_rollback - s.xact_rollback) AS xact_rollback_delta,
       (d.blks_read - s.blks_read) AS blks_read_delta,
       (d.blks_hit - s.blks_hit) AS blks_hit_delta,
       CASE WHEN ((d.blks_hit - s.blks_hit) + (d.blks_read - s.blks_read)) > 0
            THEN round((100.0 * (d.blks_hit - s.blks_hit) /
                 ((d.blks_hit - s.blks_hit) + (d.blks_read - s.blks_read)))::numeric, 4)
            ELSE NULL END AS window_hit_ratio_pct,
       (d.tup_inserted - s.tup_inserted) AS tup_inserted_delta,
       (d.tup_updated - s.tup_updated) AS tup_updated_delta,
       (d.tup_deleted - s.tup_deleted) AS tup_deleted_delta,
       round((d.tup_inserted + d.tup_updated + d.tup_deleted
             - s.tup_inserted - s.tup_updated - s.tup_deleted)::numeric
             / extract(epoch FROM m.t1 - m.t0), 1) AS tup_writes_per_s,
       (d.temp_files - s.temp_files) AS temp_files_delta,
       (d.temp_bytes - s.temp_bytes) AS temp_bytes_delta,
       (d.deadlocks - s.deadlocks) AS deadlocks_delta
FROM pg_stat_database d, snap_db s, snap_meta m
WHERE d.datname = 'arbitrage';

\echo '--- 60s delta: pg_stat_io by backend_type/object/context ---'
SELECT i.backend_type, i.object, i.context,
       (i.reads - s.reads) AS reads_delta,
       (i.writes - s.writes) AS writes_delta,
       round((i.writes - s.writes) / extract(epoch FROM m.t1 - m.t0), 1) AS writes_per_s,
       (i.writebacks - s.writebacks) AS writebacks_delta,
       (i.extends - s.extends) AS extends_delta,
       (i.hits - s.hits) AS hits_delta,
       (i.evictions - s.evictions) AS evictions_delta,
       (i.fsyncs - s.fsyncs) AS fsyncs_delta,
       round((i.fsyncs - s.fsyncs) / extract(epoch FROM m.t1 - m.t0), 1) AS fsyncs_per_s
FROM pg_stat_io i
JOIN snap_io s USING (backend_type, object, context)
CROSS JOIN snap_meta m
WHERE (i.reads - s.reads) <> 0 OR (i.writes - s.writes) <> 0
   OR (i.extends - s.extends) <> 0 OR (i.fsyncs - s.fsyncs) <> 0
   OR (i.hits - s.hits) <> 0 OR (i.evictions - s.evictions) <> 0
ORDER BY i.backend_type, i.object, i.context;

\echo '--- 60s delta: pg_stat_user_tables (DML + scans; sorted by write delta) ---'
SELECT t.relname AS table_name,
       (t.n_tup_ins - s.n_tup_ins) AS ins_delta,
       round((t.n_tup_ins - s.n_tup_ins) / extract(epoch FROM m.t1 - m.t0), 2) AS ins_per_s,
       (t.n_tup_upd - s.n_tup_upd) AS upd_delta,
       round((t.n_tup_upd - s.n_tup_upd) / extract(epoch FROM m.t1 - m.t0), 2) AS upd_per_s,
       (t.n_tup_del - s.n_tup_del) AS del_delta,
       round((t.n_tup_del - s.n_tup_del) / extract(epoch FROM m.t1 - m.t0), 2) AS del_per_s,
       (t.n_tup_hot_upd - s.n_tup_hot_upd) AS hot_upd_delta,
       (t.n_live_tup) AS n_live_tup,
       (t.n_dead_tup) AS n_dead_tup,
       (t.seq_scan - s.seq_scan) AS seq_scan_delta,
       (t.idx_scan - s.idx_scan) AS idx_scan_delta,
       (t.autovacuum_count - s.autovacuum_count) AS autovacuum_delta
FROM pg_stat_user_tables t
JOIN snap_tables s USING (relid)
CROSS JOIN snap_meta m
WHERE t.relname NOT LIKE 'snap_%'
ORDER BY (t.n_tup_ins + t.n_tup_upd + t.n_tup_del
        - s.n_tup_ins - s.n_tup_upd - s.n_tup_del) DESC;

\echo '--- 60s delta: pg_stat_user_indexes (hot tables, scan delta) ---'
SELECT s.table_name, s.index_name,
       (i.idx_scan - s.idx_scan) AS idx_scan_delta,
       (i.idx_tup_read - s.idx_tup_read) AS idx_tup_read_delta,
       (i.idx_tup_fetch - s.idx_tup_fetch) AS idx_tup_fetch_delta
FROM pg_stat_user_indexes i
JOIN snap_idx s USING (indexrelid)
WHERE s.table_name LIKE 'trader_wallet_event%'
   OR s.table_name LIKE 'trader_fill_buffer%'
   OR s.table_name LIKE 'trader_equity_intraday%'
   OR s.table_name LIKE 'trader_trades%'
   OR s.table_name LIKE 'trader_sync_state%'
   OR s.table_name LIKE 'trader_period_metrics%'
   OR s.table_name LIKE 'mark_snapshot%'
   OR s.table_name IN ('trader_registry')
ORDER BY (i.idx_scan - s.idx_scan) DESC, s.table_name, s.index_name;

\echo '--- END OF SAMPLER ---'
