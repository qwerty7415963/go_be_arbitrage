# 02 — Database Configuration

**Date:** 2026-12-27  
**Scope:** PostgreSQL runtime configuration for production instance `arbitrage-postgres-v3-mdupe6` (PG 16.16).  
**Companion:** `01-current-system-audit.md`.  
**Principle:** Tuning is currently **not applied** (empty `postgresql.auto.conf`, new v3 volume). All changes below are proposals; none have been applied.

## 1. Current configuration (verified)

Source: live `pg_settings` on 2026-12-27. `pending_restart=f` for all rows.

| Parameter | Current | Source | Pending restart |
|---|---|---|---|
| shared_buffers | 128 MB | default/config | no |
| effective_cache_size | 4 GB | default/config | no |
| work_mem | 4 MB | default/config | no |
| maintenance_work_mem | 64 MB | default/config | no |
| autovacuum_work_mem | -1 (uses maintenance_work_mem) | default | no |
| wal_buffers | 4 MB | default/config | no |
| wal_compression | off | default | no |
| wal_level | replica | default | no |
| wal_keep_size | 0 | default | no |
| max_slot_wal_keep_size | -1 | default | no |
| checkpoint_timeout | 300 s | default/config | no |
| checkpoint_completion_target | 0.9 | default/config | no |
| max_wal_size | 1024 MB | default/config | no |
| min_wal_size | 80 MB | default/config | no |
| max_connections | 100 | default/config | no |
| random_page_cost | 4 | default | no |
| effective_io_concurrency | 1 | default | no |
| autovacuum | on | default | no |
| autovacuum_max_workers | 3 | default | no |
| autovacuum_naptime | 60 s | default | no |
| autovacuum_vacuum_cost_delay | 2 ms | default | no |
| autovacuum_vacuum_cost_limit | -1 | default | no |
| bgwriter_delay | 200 ms | default | no |
| bgwriter_lru_maxpages | 100 | default | no |
| log_checkpoints | on | config | no |
| track_io_timing | off | default | no |
| track_wal_io_timing | off | default | no |
| fsync | on | default | no |
| full_page_writes | on | default | no |
| synchronous_commit | on | default | no |
| archive_mode | off | default | no |
| idle_in_transaction_session_timeout | 0 | default | no |
| statement_timeout | 0 | default | no |
| lock_timeout | 0 | default | no |
| default_statistics_target | 100 | default | no |
| huge_pages | try | default | no |
| timezone | UTC | default | no |
| postgresql.auto.conf | EMPTY | — | n/a |

Container memory limits: 0 (unlimited). `shared_preload_libraries`: not set (pg_stat_statements not loaded).

## 2. Verification: tuning not applied

- Service `arbitrage-postgres-v3-mdupe6` created 2026-12-27 12:29 CET on new volume `arbitrage-postgres-v3-mdupe6-data`.
- `postgresql.auto.conf` is empty → Phase 1 tuning (`scripts/pg_write_opt_phase1_tuning.sql`) has not been applied to this instance.
- `pg_stat_statements` is available (1.10) but not installed; `shared_preload_libraries` not set.
- Conclusion: production is running image defaults. Treat all tuning as pending work.

## 3. Memory budget analysis

### 3.1 Host budget

| Item | Value |
|---|---|
| Host RAM | 7.8 GiB |
| Observed available (audit time) | ~4 GiB |
| Swap | none |
| Backend container | 1/1 (memory limit 0) |
| Other VPS services | Redis (separate VPS `tracking_trade`, not this host's DB budget but noted) |

### 3.2 Candidate shared_buffers

| Option | Value | Rationale | Risk |
|---|---|---|---|
| A | 1 GB (recommended) | Hot data = 452 MB events + 320 MB indexes ≈ 772 MB; 1 GB covers with headroom; host retains ~3 GB for OS/cache/backend | Low |
| B | 1.5 GB | More cache for growth | Medium; less headroom for backend |
| C | 2 GB | Aggressive; original consideration | High; reduces OS page cache and backend headroom; revisit only if hit ratio < 99% after 24 h or free RAM > 2 GB |

### 3.3 Decision

- **Adopt 1 GB** `shared_buffers` (architect decision 1).
- `effective_cache_size = 5 GB` (OS cache estimate: 4 GB observed available + headroom).
- `maintenance_work_mem = 256 MB`, `autovacuum_work_mem = 128 MB` (index builds/vacuum on small tables; bounded).
- `work_mem = 4 MB` (keep; avoid per-sort memory blowup with 100 connections).

### 3.4 Revisit criteria

- Hit ratio < 99% after 24 h of tuned operation → raise `shared_buffers` to 1.5 GB.
- Free RAM > 2 GB after 24 h → consider 2 GB.
- Autovacuum/index build duration regression → adjust `maintenance_work_mem`.

## 4. WAL and checkpoint sizing

### 4.1 Measured workload

- WAL generated: 3,076,026,098 bytes (~3.08 GB) in ~3.4 h ≈ **~0.9 GB/h**.
- Checkpoints: 40 timed in 3.4 h (~1 per 5 min), `checkpoint_write_time` 8,357,108 ms, `checkpoint_sync_time` 20,647 ms.
- `pg_wal`: 19 files / 304 MB (current, small instance).
- Disk available: 368 GB.

### 4.2 Candidate max_wal_size

| Option | Value | Rationale | Risk |
|---|---|---|---|
| A | 4 GB (recommended) | ~4.4 h of WAL at 0.9 GB/h; reduces checkpoint frequency from ~1/5 min to ~1/15 min; bounded disk | Low |
| B | 8 GB | Only if sustained WAL > 2 GB/h | Medium; more recovery time, more disk |

### 4.3 Decision

- `max_wal_size = 4 GB`, `min_wal_size = 1 GB`.
- `checkpoint_timeout = 15 min` (900 s), `checkpoint_completion_target = 0.9`.
- Monitor for 24–72 h; escalate to 8 GB only if sustained WAL > 2 GB/h (DB-013).

### 4.4 Retention risk

- With `archive_mode=off` and no replication slots, WAL is recycled; risk is checkpoint frequency, not unbounded retention.
- `wal_keep_size=0` and `max_slot_wal_keep_size=-1` are acceptable with zero replication slots; revisit if replication is added.

## 5. WAL compression

### 5.1 Options

| Option | CPU | Compression ratio | Notes |
|---|---|---|---|
| off (current) | none | 1.0× | baseline |
| pglz | high | moderate | legacy default for toast; not recommended for WAL |
| lz4 (recommended) | low | good | fast, available in PG 16 on alpine |
| zstd | medium | best | better ratio but more CPU; defer |

### 5.2 Decision

- `wal_compression = lz4` (architect decision 3). Balance CPU/IO; revisit zstd if IO-bound and CPU headroom exists.

## 6. Connection and pool

### 6.1 PostgreSQL side

- Keep `max_connections = 100` (architect decision 4). Avoid raising; use pooling.
- Set `idle_in_transaction_session_timeout = 60 s`, `statement_timeout = 30 s`, `lock_timeout = 10 s` at DB level as safety nets.

### 6.2 Application pool (`internal/database/database.go`, `internal/config/config.go`)

Current (after DB-004):
- `MaxOpenConns` default 20, `MaxIdleConns` default 5, `ConnMaxLifetime` 5 min, `ConnMaxIdleTime` 5 min.
- `statement_timeout` 30 s and `lock_timeout` 10 s via pgx pool `RuntimeParams` (DB-level keeps `idle_in_transaction_session_timeout` 60 s; app does not set it).
- Env vars: `ARBITRAGE_DB_MAX_OPEN_CONNS`, `ARBITRAGE_DB_MAX_IDLE_CONNS`, `ARBITRAGE_DB_CONN_MAX_LIFETIME`, `ARBITRAGE_DB_CONN_MAX_IDLE_TIME`, `ARBITRAGE_DB_STATEMENT_TIMEOUT`, `ARBITRAGE_DB_LOCK_TIMEOUT`.

Backfill override: run dedicated process with `ARBITRAGE_DB_STATEMENT_TIMEOUT=0`, or per-transaction `SET LOCAL statement_timeout = 0`.
Rollback: revert env to `ARBITRAGE_DB_MAX_OPEN_CONNS=25`, `ARBITRAGE_DB_MAX_IDLE_CONNS=25`, `ARBITRAGE_DB_STATEMENT_TIMEOUT=0`, `ARBITRAGE_DB_LOCK_TIMEOUT=0`.

### 6.3 Budget

- 20 app connections + admin/monitoring + migration headroom < 100 `max_connections`. Safe.

## 7. Reload vs restart matrix

| Parameter | Requires restart | Notes |
|---|---|---|
| shared_buffers | yes | reload not enough |
| effective_cache_size | no (reload) | planner hint |
| work_mem | no | per-session |
| maintenance_work_mem | no | |
| autovacuum_work_mem | no | |
| wal_buffers | yes (typically) | set via config; reload may warn |
| wal_compression | no | new WAL only |
| checkpoint_timeout | no | |
| checkpoint_completion_target | no | |
| max_wal_size | no | |
| min_wal_size | no | |
| max_connections | yes | |
| random_page_cost | no | |
| effective_io_concurrency | no | |
| autovacuum* | no (most) | `autovacuum_max_workers` requires restart |
| bgwriter_* | no | |
| log_checkpoints | no | |
| track_io_timing | no | |
| track_wal_io_timing | no | |
| fsync | no (but dangerous) | |
| full_page_writes | no | |
| synchronous_commit | no | |
| archive_mode | yes | |
| idle_in_transaction_session_timeout | no | |
| statement_timeout | no | |
| lock_timeout | no | |
| default_statistics_target | no | |
| huge_pages | yes | |
| timezone | yes (session default) | |
| shared_preload_libraries (pg_stat_statements) | yes | |

### 7.1 Commands (infra — approval required)

- Apply settings via `ALTER SYSTEM SET …;` then `SELECT pg_reload_conf();` for reload-only params.
- For restart-required params, update service: `docker service update --force arbitrage-postgres-v3-mdupe6` (never `docker restart`).
- Install extension: after restart, `CREATE EXTENSION IF NOT EXISTS pg_stat_statements;` in database `arbitrage`.
- Snapshot before: copy `postgresql.auto.conf` (currently empty) and record `pg_settings` dump.

## 8. Proposed changes

### 8.1 DB-001 — Apply PostgreSQL tuning

**Current problem:** Empty `auto.conf`; all defaults; 40 timed checkpoints in 3.4 h; 169,446 backend buffer writes; low cache relative to hot data.  
**Evidence:** §1, §5.1–5.3 of `01-current-system-audit.md`.  
**Root cause:** Phase 1 tuning never applied to v3 instance.  
**Proposed solution:** Apply settings in §3–§5 via `ALTER SYSTEM` + reload/restart as per §7.  
**Affected files/objects:** PostgreSQL instance; `scripts/pg_write_opt_phase1_tuning.sql` (reference).  
**Expected impact:** Fewer checkpoints (target ~1/15 min), lower backend writes, better cache hit, IO timing visible.  
**Complexity:** Low.  
**Risks/trade-offs:** Restart required for `shared_buffers`/`wal_buffers`/`max_connections` (max_connections unchanged); transient connection drop during service update.  
**Dependencies:** DB-002 (restart can be combined).  
**Testing strategy:** Before/after capture of `pg_stat_bgwriter`, `pg_stat_wal`, `pg_stat_io`, checkpoint counts over 24 h.  
**Acceptance criteria:** `postgresql.auto.conf` populated with target values; `pending_restart=f` for all; checkpoint frequency ≤ 1/10 min over 24 h; no errors in logs.  
**Rollback:** `ALTER SYSTEM RESET` per key or restore empty `auto.conf` + service update; see §9.  
**Priority:** P0.

### 8.2 DB-002 — Enable pg_stat_statements

**Current problem:** No per-query attribution; extension available but not installed.  
**Evidence:** `pg_available_extensions` shows 1.10 available/not installed; `shared_preload_libraries` not set.  
**Root cause:** Not enabled.  
**Proposed solution:** Set `shared_preload_libraries='pg_stat_statements'`, restart, `CREATE EXTENSION IF NOT EXISTS pg_stat_statements;`, add baseline sampler (periodic capture of top queries).  
**Affected files/objects:** PostgreSQL instance; new sampler job (location TBD, e.g. `scripts/` or ops).  
**Expected impact:** Query-level attribution for DB-011/DB-015 and regression detection.  
**Complexity:** Low.  
**Risks/trade-offs:** Restart required; small overhead (track_planning/IO optional). Enable `pg_stat_statements.track = all` initially, then top-N.  
**Dependencies:** Combined with DB-001 restart.  
**Testing strategy:** Verify extension present and `pg_stat_statements` view populated after workload.  
**Acceptance criteria:** Extension installed in `arbitrage` DB; non-empty view; sampler running.  
**Rollback:** Remove from `shared_preload_libraries`, restart, `DROP EXTENSION`.  
**Priority:** P0.

### 8.3 DB-004 — Connection pool hardening

**Current problem:** 25/25 pool, no idle timeout, no statement/idle/lock timeouts; over-provisioned vs needed.  
**Evidence:** `internal/database/database.go:32–34`, `internal/config/config.go:179–181`.  
**Root cause:** Defaults and missing pool fields.  
**Proposed solution:** Change pool to 20 max / 5 min, `ConnMaxIdleTime=5m`, add statement (30 s), idle-in-tx (60 s), lock (10 s) timeouts; add env vars.  
**Affected files/objects:** `internal/database/database.go`, `internal/config/config.go`, deployment env.  
**Expected impact:** Reduced idle connections (23 observed idle), faster failure on stuck queries, better resource use.  
**Complexity:** Medium.  
**Risks/trade-offs:** Queries legitimately > 30 s (backfill) may fail; need per-operation override or higher timeout for admin/backfill paths.  
**Dependencies:** DB-001 (DB-level timeouts).  
**Testing strategy:** Unit tests in `internal/database/database_test.go`; integration smoke; load test.  
**Acceptance criteria:** Pool stats show MaxConns=20, MinConns=5; timeouts enforced; no regression in integration tests.  
**Rollback:** Revert env vars to 25/25 and remove timeout settings; redeploy.  
**Priority:** P0.

## 9. Rollback procedures

1. **Snapshot:** Before changes, save `postgresql.auto.conf` (currently empty) and a `pg_settings` dump to a dated backup file (e.g. `pg_settings_2026-12-27.pre-tuning.sql`).
2. **Reload-only rollback:** `ALTER SYSTEM RESET <param>; SELECT pg_reload_conf();` for each changed reloadable param.
3. **Restart-required rollback:** restore `auto.conf` (or `ALTER SYSTEM RESET`), then `docker service update --force arbitrage-postgres-v3-mdupe6`; verify `pending_restart=f`.
4. **Extension rollback:** `DROP EXTENSION pg_stat_statements;` remove from `shared_preload_libraries`; restart.
5. **Pool rollback:** revert env vars and redeploy backend image.
6. **Verification:** `SHOW` key params; `pg_stat_activity` counts; health checks; compare 24 h metrics to pre-change baseline.

## 10. Post-change verification checklist

- [ ] `postgresql.auto.conf` contains intended settings.
- [ ] `pending_restart=f` for all changed params after restart.
- [ ] `pg_stat_statements` installed and populated.
- [ ] Checkpoint frequency reduced (target ≤ 1/10 min) over 24 h.
- [ ] Hit ratio remains ≥ 99%.
- [ ] No increase in errors/deadlocks.
- [ ] Backend pool stats: MaxConns=20, MinConns=5.
- [ ] Document actual values in this file (update §1).

## 11. Open items

- Confirm restart window for backend (SIWE domain panic history; ensure env correct before restart) — DB-008.
- Decide `shared_buffers` final (1 GB recommended) — DB-001.
- Decide `max_wal_size` final (4 GB recommended) — DB-001/DB-013.
- Approve dropping legacy dedup index — DB-003 (see 03).
- No destructive or infra changes were made during this audit.
