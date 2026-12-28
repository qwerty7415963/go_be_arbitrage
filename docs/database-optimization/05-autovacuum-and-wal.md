# 05 — Autovacuum and WAL / Checkpoint

**Date:** 2026-12-27  
**Scope:** Autovacuum behaviour (DB-012) and WAL/checkpoint behaviour (DB-013) on production PostgreSQL `arbitrage-postgres-v3-mdupe6` (PG 16.16). No code, migration, or production state was changed.  
**Companion:** `01-current-system-audit.md`, `02-database-configuration.md`, `03-ingestion-optimization.md`, `06-partitioning-and-retention.md`.  
**Task IDs:** DB-012 (autovacuum targeted), DB-013 (WAL/checkpoint validation).  

## 1. Verified WAL and checkpoint statistics

Source: `pg_stat_wal`, `pg_stat_bgwriter`, `pg_stat_io`, `pg_wal` directory on 2026-12-27. Counters are since postmaster start 2026-12-27 11:29:13 UTC (~3.4 h at audit time); they are short-window rates, not steady state.

### 1.1 `pg_stat_wal` (since 11:29 UTC)

| Metric | Value |
|---|---:|
| records | 12,726,457 |
| FPI (full page images) | 211,316 |
| bytes | 3,076,026,098 (~3.08 GB) |
| writes | 132,211 |
| sync | 130,388 |
| buffers_full | 217 |
| Derived rate | ~0.9 GB WAL/hour (3.08 GB / 3.4 h) |

### 1.2 `pg_stat_bgwriter`

| Metric | Value |
|---|---:|
| checkpoints_timed | 40 |
| checkpoints_req | 1 |
| checkpoint_write_time | 8,357,108 ms |
| checkpoint_sync_time | 20,647 ms |
| buffers_checkpoint | 244,601 |
| buffers_clean | 97,838 |
| maxwritten_clean | 77 |
| buffers_backend | 169,446 |
| buffers_backend_fsync | 0 |
| buffers_alloc | 207,873 |

Derived: 40 timed checkpoints in 3.4 h ≈ one every ~5 min, consistent with `checkpoint_timeout = 300 s` being the binding constraint with `max_wal_size = 1 GB`. `buffers_backend` (169,446) is of the same order as `buffers_checkpoint` (244,601), i.e. backends are doing a large share of the page writes themselves.

### 1.3 `pg_stat_io` (top paths)

| Path | Reads / Writes / Evictions / Reuses |
|---|---|
| checkpointer relation writes | 244,928 writes, 9,870 fsyncs |
| bgwriter writes | 98,305 |
| autovacuum worker | 332,236 reads, 22,450 writes, 5,847 evictions, 326,207 reuses |
| client backend | 60,088 reads, 678 writes, 185,205 evictions, 145 reuses |

Client backends evict far more than they reuse (185,205 vs 145). With `shared_buffers = 128 MB` against 452 MB of `trader_wallet_event_202612` plus 320 MB of its indexes, the cache is undersized relative to the hot set; backends are forced to write/evict pages themselves.

### 1.4 WAL directory

| Item | Value |
|---|---|
| `pg_wal` | 19 files / 304 MB |
| replication slots | 0 |
| `archive_mode` | off |

With no replication slots and `archive_mode = off`, WAL is recycled; the risk is checkpoint frequency, not unbounded WAL retention.

## 2. Root cause analysis of WAL / checkpoint churn

1. **Untuned defaults on a fresh volume** (evidence: empty `postgresql.auto.conf`, service `arbitrage-postgres-v3-mdupe6` created 2026-12-27). Phase 1 tuning SQL was never applied to this instance. Impact: 128 MB `shared_buffers`, 1 GB `max_wal_size`, 5 min checkpoints, no WAL compression, no IO timing. → DB-001, DB-013.
2. **Checkpoint cadence too aggressive** (evidence: 40 timed checkpoints in 3.4 h ≈ one per 5 min). `checkpoint_timeout = 300 s` with `max_wal_size = 1 GB` and ~0.9 GB/h WAL generation makes time, not size, the binding trigger. `checkpoint_write_time` 8.36 M ms dominates. → DB-001, DB-013.
3. **Small buffer cache relative to hot data** (evidence: client backends 185,205 evictions vs 145 reuses; `buffers_backend` 169,446). `shared_buffers = 128 MB` vs ~772 MB hot data (452 MB events + 320 MB indexes). → DB-001.
4. **WAL compression disabled** (evidence: `wal_compression = off`). FPI count is modest on this fresh instance (211,316 in 3.4 h) but grows with write volume; uncompressed FPIs and page images inflate WAL and checkpoint write volume. Historical baseline saw 78.5 M FPIs. → DB-013.
5. **No IO timing visibility** (evidence: `track_io_timing = off`, `track_wal_io_timing = off`). Without per-path IO timing, the relative cost of backend writes vs checkpointer vs autovacuum cannot be attributed. → DB-002, DB-013.
6. **Autovacuum competing for IO** (evidence: autovacuum worker 332,236 reads, 5,847 evictions in 3.4 h). Vacuum on hot tables adds read/write load during checkpoint windows. Targeted autovacuum tuning (DB-012) reduces this churn.

Note: historical baseline numbers in `plans/pg-write-optimization/contract.md` (527 GB WAL, 78.5 M FPI, 2,508 checkpoints, 32.68% hit ratio) describe the old, large instance. Do not size from them; use the current measurements above.

## 3. Autovacuum audit

Source: `pg_stat_user_tables`, `pg_stat_user_indexes`, `pg_settings` on 2026-12-27.

### 3.1 Current autovacuum settings

| Parameter | Current |
|---|---|
| `autovacuum` | on |
| `autovacuum_max_workers` | 3 |
| `autovacuum_naptime` | 60 s |
| `autovacuum_vacuum_cost_delay` | 2 ms |
| `autovacuum_vacuum_cost_limit` | -1 (uses global default) |
| `autovacuum_work_mem` | -1 (uses `maintenance_work_mem` = 64 MB) |
| `maintenance_work_mem` | 64 MB |

### 3.2 Dead tuples and HOT ratios (verified)

| Table | Size | Inserts | Updates | Dead tuples | HOT ratio |
|---|---:|---:|---:|---:|---:|
| `trader_registry` | 7.5 MB | 14,356 | 202,413 | 3,379 (~19%) | 0.0% |
| `trader_sync_state` | 720 KB | — | 7,225 | low | 0.0% |
| `mark_snapshot` | 616 KB | — | 379,722 / 428,494 | low | 88.6% |
| `trader_leaderboard_ref` | — | — | — | low | 98.3% |
| `trader_period_metrics` | — | — | — | low | 56.3% |
| `trader_wallet_event_202612` | 452 MB total | 503,857 | — | 304 | — |
| `fill_buffer_2026w52` | 78 MB | 277,295 | — | 0 | — |

No table exceeds 10,000 dead tuples (max `trader_registry` 3,379). No invalid indexes. XID age: parents artifact 2,147,483,647 (artifact); real tables max ~134,877 — no wraparound risk.

### 3.3 HOT update diagnosis

- `trader_registry`: 202,413 updates, 0.0% HOT. Updates touch columns covered by indexes (registry status/last_seen/counts) and the table uses default `fillfactor = 100`, leaving no free space for HOT chains. Result: every update writes a new index entry, amplifying WAL and index maintenance.
- `trader_sync_state`: 7,225 updates, 0.0% HOT. Same cause — updated columns are indexed and fillfactor is 100.
- `mark_snapshot`: 88.6% HOT — good reference; its updated columns are not heavily indexed and updates land in free space.
- `trader_leaderboard_ref`: 98.3% HOT — best case in the system.

### 3.4 Reloptions

No hot table carries reloptions (`pg_class.reloptions` empty for `trader_registry`, `trader_sync_state`, `mark_snapshot`, `trader_wallet_event` children, `fill_buffer` children). Autovacuum uses global defaults for all of them.

### 3.5 Conclusion

Dead-tuple volume is not the problem (max 3,379). The problem is **update amplification** on `trader_registry` and `trader_sync_state`: 0% HOT means each update becomes an index write, and the default autovacuum cadence (naptime 60 s, scale factor defaults) does not react fast enough to compact HOT chains that never form. Targeted reloptions plus a faster naptime address this without global autovacuum churn.

## 4. Proposed autovacuum changes (DB-012)

### 4.1 Per-table reloptions

Apply via `ALTER TABLE … SET (…)` (no restart required). Start with the two HOT-failure tables; extend to others only with evidence.

`trader_registry`:
```sql
ALTER TABLE trader_registry SET (
    fillfactor = 90,
    autovacuum_vacuum_scale_factor = 0.05,
    autovacuum_analyze_scale_factor = 0.02,
    autovacuum_vacuum_cost_limit = 1000
);
```

`trader_sync_state`:
```sql
ALTER TABLE trader_sync_state SET (
    fillfactor = 90,
    autovacuum_vacuum_scale_factor = 0.05,
    autovacuum_analyze_scale_factor = 0.02,
    autovacuum_vacuum_cost_limit = 1000
);
```

Rationale:
- `fillfactor = 90` leaves ~10% free space per page so updates to non-indexed columns can be applied as HOT updates, avoiding index writes. 90 is a conservative starting point; raise to 85 only if HOT ratio stays < 50% after one week.
- `autovacuum_vacuum_scale_factor = 0.05` (contract D2) triggers vacuum at 5% dead tuples instead of the default 20%, so HOT chains are pruned promptly on small, hot tables.
- `autovacuum_analyze_scale_factor = 0.02` keeps planner stats fresh given 202k updates.
- Per-table `autovacuum_vacuum_cost_limit = 1000` lets vacuum on these tables make progress without monopolising IO; global cost limit stays conservative.

Candidates to add later, only with evidence:
- `mark_snapshot` (already 88.6% HOT; only if HOT ratio regresses).
- `trader_period_metrics` (56.3% HOT; only if update rate grows).
- `trader_wallet_event` partitions are append-mostly; default autovacuum is adequate. Do not tune unless dead tuples exceed 5% of live rows.

### 4.2 Global autovacuum settings

| Parameter | Current | Proposed | Requires restart |
|---|---|---|---|
| `autovacuum_naptime` | 60 s | 30 s | no |
| `autovacuum_work_mem` | -1 (64 MB) | 128 MB | no |
| `autovacuum_vacuum_cost_delay` | 2 ms | 2 ms (keep) | no |
| `autovacuum_vacuum_cost_limit` | -1 | 500 (global default for un-tuned tables) | no |
| `autovacuum_max_workers` | 3 | 3 (keep; raise to 4 only if vacuum lag observed) | yes |

`autovacuum_work_mem = 128 MB` bounds vacuum memory for index cleanup on the small hot tables without the 512 MB maintenance_work_mem footprint. `autovacuum_naptime = 30 s` (contract D2) halves the reaction delay so the more aggressive scale factor actually triggers promptly.

### 4.3 Expected impact

- `trader_registry` and `trader_sync_state` HOT ratio moves from 0.0% toward the `mark_snapshot` reference (≥ 50% within one week).
- Fewer index writes per update → lower WAL volume and index maintenance on the two hottest update tables.
- No change to retention, partitioning, or query results.

### 4.4 Risks / trade-offs

- Lower `fillfactor` increases table size by ~10%; acceptable for 7.5 MB + 720 KB tables.
- More frequent vacuum increases IO; bounded by per-table cost limit and the 30 s naptime.
- `autovacuum_max_workers` change requires a restart; deferred unless vacuum lag is measured.

### 4.5 Dependencies

- DB-001 (memory/tuning apply) should land first so vacuum has headroom.
- DB-015 (observability) to measure HOT ratio deltas (`n_tup_hot_upd` / `n_tup_upd` from `pg_stat_user_tables`).

### 4.6 Testing / verification

- Before/after capture of `pg_stat_user_tables.n_tup_upd`, `n_tup_hot_upd`, `n_dead_tup`, `last_autovacuum`, `last_autoanalyze` for the two tables over 7 days.
- Query: HOT ratio = `n_tup_hot_upd::float / NULLIF(n_tup_upd, 0)`.

### 4.7 Acceptance criteria

- `trader_registry` and `trader_sync_state` HOT ratio ≥ 50% after 7 days of tuned operation.
- Dead tuples remain < 5% of live rows on both tables.
- No increase in autovacuum errors or lock waits.

### 4.8 Rollback

- `ALTER TABLE trader_registry RESET (fillfactor, autovacuum_vacuum_scale_factor, autovacuum_analyze_scale_factor, autovacuum_vacuum_cost_limit);` (and the same for `trader_sync_state`).
- `ALTER SYSTEM RESET autovacuum_naptime; ALTER SYSTEM RESET autovacuum_work_mem; ALTER SYSTEM RESET autovacuum_vacuum_cost_limit; SELECT pg_reload_conf();`

### 4.9 Priority

P1. Low risk, targeted. Can be applied independently of DB-001 but recommended after it.

### 4.10 DB-012 — Consolidated change record

- **Current problem:** `trader_registry` and `trader_sync_state` have 0.0% HOT update ratio with 202,413 and 7,225 updates respectively, causing index write amplification and ~19% dead tuples on `trader_registry`.
- **Evidence:** §3.2, §3.3, §3.4; audit §5.5, §7.11.
- **Root cause:** Updated columns are covered by indexes and tables use default `fillfactor = 100`, leaving no free space for HOT chains; global autovacuum defaults (naptime 60 s, scale factor 20%) react too slowly.
- **Proposed solution:** Apply per-table reloptions (fillfactor 90, vacuum scale factor 0.05, analyze scale factor 0.02, vacuum cost limit 1000) to `trader_registry` and `trader_sync_state`; set global naptime 30 s, `autovacuum_work_mem` 128 MB, global cost limit 500.
- **Affected files/objects:** `trader_registry`, `trader_sync_state` tables; PostgreSQL settings (`autovacuum_naptime`, `autovacuum_work_mem`, `autovacuum_vacuum_cost_limit`).
- **Expected impact:** HOT ratio ≥ 50% within one week; fewer index writes and lower WAL volume on the two hottest update tables.
- **Complexity:** Low.
- **Risks/trade-offs:** ~10% table size increase; more frequent vacuum IO bounded by cost limits.
- **Dependencies:** DB-001 (headroom), DB-015 (measurement).
- **Testing strategy:** 7-day before/after capture of `n_tup_upd`, `n_tup_hot_upd`, `n_dead_tup`, `last_autovacuum`, `last_autoanalyze`; compute HOT ratio.
- **Acceptance criteria:** HOT ratio ≥ 50% after 7 days; dead tuples < 5% of live rows; no autovacuum errors or lock waits.
- **Rollback:** `ALTER TABLE ... RESET (...)` for both tables; `ALTER SYSTEM RESET` for the global params + `pg_reload_conf()`.
- **Priority:** P1.

## 5. WAL and checkpoint changes (DB-013)

### 5.1 Proposed settings

| Parameter | Current | Proposed | Requires restart |
|---|---|---|---|
| `wal_compression` | off | lz4 | no (new WAL only) |
| `max_wal_size` | 1024 MB | 4 GB | no |
| `min_wal_size` | 80 MB | 1 GB | no |
| `checkpoint_timeout` | 300 s | 900 s (15 min) | no |
| `checkpoint_completion_target` | 0.9 | 0.9 (keep) | no |
| `track_wal_io_timing` | off | on | no |
| `track_io_timing` | off | on | no |

Source of decision: `02-database-configuration.md` §4–§5. `02` adopts `wal_compression = lz4` (architect decision 3) and `max_wal_size = 4 GB` with a 24–72 h monitoring gate before escalating to 8 GB. Note: the earlier contract D2 specified `zstd` and `shared_buffers = 2 GB`; `02` supersedes with `lz4` and `1 GB shared_buffers` for this instance. Follow `02` unless measurement justifies otherwise.

### 5.2 `max_wal_size` 4 GB vs 8 GB decision rule

- Adopt 4 GB first (~4.4 h of WAL at the measured 0.9 GB/h; reduces checkpoint frequency from ~1/5 min to ~1/15 min).
- Escalate to 8 GB only if sustained WAL generation exceeds 2 GB/h over a 24–72 h window, or checkpoint frequency remains > 1/10 min after 4 GB is applied.
- Do not adopt 8 GB on this small instance without evidence: more recovery time and more disk per checkpoint, with no demonstrated benefit.

### 5.3 `wal_compression` scope

- `wal_compression = lz4` applies to WAL records written after the setting is applied; existing WAL is unaffected.
- Keep `full_page_writes = on` and `fsync = on`. Compression does not replace them.
- `synchronous_commit = on` unchanged (contract D2 / out of scope to disable).

### 5.4 Monitoring checkpoints_req vs checkpoints_timed

- Track `checkpoints_req` (forced by WAL volume) vs `checkpoints_timed` (forced by timeout). A healthy tuned system shows `checkpoints_timed` dominant and `checkpoints_req` near zero.
- Current: 40 timed / 1 req. After tuning, expect timed count to fall roughly in proportion to the timeout increase (5 min → 15 min) and `checkpoints_req` to stay low. If `checkpoints_req` rises toward parity with timed, `max_wal_size` is too small for the write rate → escalate.

### 5.5 Expected impact

- Checkpoint frequency drops from ~1/5 min to ~1/15 min; `checkpoint_write_time` per hour falls proportionally.
- Backend buffer writes (`buffers_backend`) fall as `shared_buffers` grows (DB-001) and checkpoint pressure eases.
- WAL bytes per hour fall as lz4 compresses FPIs and page images.
- IO timing becomes visible for attribution.

### 5.6 Risks / trade-offs

- Larger `max_wal_size` increases recovery time after a crash and disk usage during bursts; bounded by 4 GB decision rule.
- Longer `checkpoint_timeout` means more WAL to replay on restart; acceptable at 4 GB.
- lz4 adds small CPU per WAL record; net IO reduction is expected to dominate on this 3-vCPU box. Revisit zstd if IO-bound with CPU headroom.

### 5.7 Dependencies

- DB-001 (shared_buffers / restart window) can be combined with the `track_*` and `wal_compression` reloads; `shared_buffers` itself requires a restart.
- DB-002 (pg_stat_statements) shares the restart window.

### 5.8 Testing / verification

- Before/after: 24 h capture of `pg_stat_wal` (records, FPI, bytes, sync), `pg_stat_bgwriter` (checkpoint counts, write/sync times, buffers_*), `pg_stat_io` (by backend type), disk usage of `pg_wal`.
- Verify `SHOW wal_compression`, `SHOW max_wal_size`, `SHOW checkpoint_timeout`, `SHOW track_wal_io_timing`.

### 5.9 Acceptance criteria

- `postgresql.auto.conf` contains the target values; `pending_restart = f` for all.
- Checkpoint frequency ≤ 1/10 min over 24 h.
- `checkpoints_req` / `checkpoints_timed` ratio < 0.1 over 24 h.
- No increase in errors/deadlocks; hit ratio remains ≥ 99%.

### 5.10 Rollback

- `ALTER SYSTEM RESET` per key for reloadable params; restart-required params via service update with restored `auto.conf` (see `02-database-configuration.md` §9).
- `wal_compression` reset to `off` affects only new WAL; no data risk.

### 5.11 Priority

P0 for `wal_compression`, `max_wal_size`, `checkpoint_timeout`, `track_wal_io_timing`. Combined with DB-001 restart window.

### 5.12 DB-013 — Consolidated change record

- **Current problem:** Checkpoint cadence is too aggressive (40 timed checkpoints in 3.4 h, ~1/5 min), WAL compression is off, and IO timing is disabled, so checkpoint/write pressure dominates and cannot be attributed.
- **Evidence:** §1.1, §1.2, §1.3; audit §5.2, §5.3, §6.2.
- **Root cause:** Untuned defaults on the fresh v3 instance (`checkpoint_timeout = 300 s`, `max_wal_size = 1 GB`, `wal_compression = off`, `track_io_timing = off`); time, not WAL volume, is the binding checkpoint trigger.
- **Proposed solution:** Set `wal_compression = lz4`, `max_wal_size = 4 GB`, `min_wal_size = 1 GB`, `checkpoint_timeout = 15 min`, `track_wal_io_timing = on`, `track_io_timing = on`; monitor `checkpoints_req` vs `checkpoints_timed`; decide 4 vs 8 GB on evidence.
- **Affected files/objects:** PostgreSQL settings; `postgresql.auto.conf`.
- **Expected impact:** Checkpoint frequency ~1/15 min; lower WAL bytes/hour; IO timing visible for attribution.
- **Complexity:** Low.
- **Risks/trade-offs:** Larger recovery time/disk during bursts; longer replay window; small CPU cost for lz4.
- **Dependencies:** DB-001 (shared_buffers/restart window), DB-002 (pg_stat_statements restart window).
- **Testing strategy:** 24 h before/after capture of `pg_stat_wal`, `pg_stat_bgwriter`, `pg_stat_io`, `pg_wal` size; verify applied settings.
- **Acceptance criteria:** `postgresql.auto.conf` contains target values; `pending_restart = f`; checkpoint frequency ≤ 1/10 min over 24 h; req/timed ratio < 0.1; no errors/deadlocks; hit ratio ≥ 99%.
- **Rollback:** `ALTER SYSTEM RESET` per key for reloadable params; restart-required params via service update with restored `auto.conf`.
- **Priority:** P0.

## 6. WAL compression effectiveness (pglz vs lz4 vs zstd)

| Option | CPU cost | Compression ratio | Availability (PG 16 alpine) | Verdict |
|---|---|---|---|---|
| off (current) | none | 1.0× | yes | baseline; no CPU, maximum WAL/IO |
| pglz | high | moderate | yes (legacy toast default) | not recommended for WAL; slow, moderate ratio |
| lz4 (recommended) | low | good | yes | best CPU/IO balance for this box |
| zstd | medium | best | yes (PG 14+) | better ratio, more CPU; defer unless IO-bound with CPU headroom |

Guidance:
- Prefer lz4 when CPU is the scarce resource (this instance: 3 vCPU, no headroom budget for compression on the write path) and IO is the bottleneck.
- Prefer zstd only when measurement shows IO still saturated after lz4 and CPU utilisation stays below ~60% on the write path.
- pglz is retained for toast compression compatibility only; do not select it for WAL.
- Compression interacts with `full_page_writes`: FPIs are the main compressible payload, so benefit scales with FPI rate, not raw record count. On this fresh instance the FPI rate is low (211,316 in 3.4 h); the benefit will be larger once write volume grows toward the historical baseline.

## 7. Proposed changes (summary)

| Task | Change | Priority |
|---|---|---|
| DB-012 | Per-table reloptions on `trader_registry`, `trader_sync_state` (fillfactor 90, scale factor 0.05, analyze 0.02, cost limit 1000); global naptime 30 s, `autovacuum_work_mem` 128 MB, global cost limit 500 | P1 |
| DB-013 | `wal_compression = lz4`, `max_wal_size = 4 GB`, `min_wal_size = 1 GB`, `checkpoint_timeout = 15 min`, `track_wal_io_timing = on`, `track_io_timing = on`; monitor `checkpoints_req` vs `checkpoints_timed`; decide 4 vs 8 GB on evidence | P0 |

## 8. Verification queries (read-only)

Run these as read-only `SELECT`s; do not reset stats before a capture window is complete.

### 8.1 WAL deltas

```sql
-- Snapshot before and after a window; compute deltas by subtraction.
SELECT wal_records, wal_fpi, wal_bytes, wal_buffers_full, wal_write, wal_sync,
       stats_reset
FROM pg_stat_wal;
```

### 8.2 Checkpoint / bgwriter

```sql
SELECT checkpoints_timed, checkpoints_req,
       checkpoint_write_time, checkpoint_sync_time,
       buffers_checkpoint, buffers_clean, maxwritten_clean,
       buffers_backend, buffers_backend_fsync, buffers_alloc,
       stats_reset
FROM pg_stat_bgwriter;
```

### 8.3 IO by backend type

```sql
SELECT backend_type,
       reads, read_time, writes, write_time,
       extends, extend_time, fsyncs, fsync_time,
       evictions, reuses, hits
FROM pg_stat_io
ORDER BY backend_type;
```

### 8.4 Autovacuum / HOT verification

```sql
SELECT schemaname, relname,
       n_tup_ins, n_tup_upd, n_tup_hot_upd, n_tup_del, n_dead_tup, n_live_tup,
       last_vacuum, last_autovacuum, last_analyze, last_autoanalyze
FROM pg_stat_user_tables
WHERE relname IN ('trader_registry', 'trader_sync_state', 'mark_snapshot',
                  'trader_period_metrics', 'trader_leaderboard_ref')
ORDER BY relname;

-- HOT ratio
SELECT relname,
       n_tup_hot_upd::float / NULLIF(n_tup_upd, 0) AS hot_ratio
FROM pg_stat_user_tables
WHERE relname IN ('trader_registry', 'trader_sync_state');

-- Reloptions on hot tables
SELECT c.relname, pg_get_userbyid(c.relowner) AS owner, c.reloptions
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = 'public'
  AND c.relname IN ('trader_registry', 'trader_sync_state', 'mark_snapshot');
```

### 8.5 XID age

```sql
SELECT c.relname, age(c.relfrozenxid) AS xid_age
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = 'public' AND c.relkind IN ('r','p')
ORDER BY xid_age DESC
LIMIT 20;
```

## 9. Open items

- Approval to apply DB-012/DB-013 (reload + combined restart with DB-001/DB-002). DB-013 WAL settings are reloadable except where combined with the restart window.
- Confirm `wal_compression = lz4` availability on the alpine image (verified in `02` §5; re-check at apply time).
- Decide 4 GB vs 8 GB `max_wal_size` after 24–72 h of measurement (DB-013).
- Confirm deployed image provenance vs uncommitted Phase 2/3 code before attributing write rates (DB-008).
- No destructive or infra changes were made during this audit.