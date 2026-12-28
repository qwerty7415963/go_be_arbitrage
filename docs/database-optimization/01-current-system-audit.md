# 01 — Current System Audit

**Date:** 2026-12-27  
**Scope:** Production PostgreSQL (VPS 100.77.189.117) + repository `D:\Code projects\go_be_arbitrage` (migrations, write-path code, config).  
**Method:** Read-only verification on VPS + static repo audit. No application code, migration, or production state was changed.  
**Audience:** Engineering / DBA / planning.  
**Companion:** `02-database-configuration.md` (configuration and tuning plan).

## 1. Executive summary

- Production runs **PostgreSQL 16.16** in a fresh Docker service `arbitrage-postgres-v3-mdupe6` on a **new volume** `arbitrage-postgres-v3-mdupe6-data` (created 2026-12-27 12:29 CET). Data is therefore **not** the 527 GB / 78.5 M FPI historical baseline referenced in `plans/pg-write-optimization/contract.md`; it is a small, newly initialized instance (single largest table 452 MB).
- The database is currently **untuned**: `postgresql.auto.conf` is empty, so every parameter is the image default. Phase 1 tuning SQL (`scripts/pg_write_opt_phase1_tuning.sql`) has **not** been applied to this instance.
- Despite being untuned, the instance shows **excellent read cache behaviour** (hit ratio 99.35%) because the working set fits in memory, but **write/checkpoint pressure is the dominant cost**: 40 timed checkpoints in ~3.4 h, `checkpoint_write_time` 8,357,108 ms, `checkpoint_sync_time` 20,647 ms.
- Migration state is `schema_migrations version 74, dirty=f` (clean). However, migration `000073` is a **no-op in production** because it drops a constraint using the wrong name; the legacy 125 MB unique index remains.
- `pg_stat_statements` is **available but not installed**, so per-query attribution is currently impossible; the audit relies on table/index stats and code inspection.
- Phase 2/3 code exists in the working tree but is **uncommitted** (per `plans/pg-write-optimization/checkpoints.md`): batched UNNEST writes, weekly fill_buffer partitions, hash dedup. Deployed-image provenance must be verified (DB-008).
- No table exceeds 10 k dead tuples (max `trader_registry` 3,379); no invalid indexes; no reloptions on hot tables. Autovacuum HOT ratios are poor on `trader_registry` (0.0%) and `trader_sync_state` (0.0%).

## 2. Method and scope

### 2.1 Verification performed (read-only)

- Host: `uname`, `/proc/meminfo`, `df`, Docker service/container inspection.
- PostgreSQL: `SHOW`/`pg_settings`, `pg_stat_wal`, `pg_stat_bgwriter`, `pg_stat_io`, `pg_stat_database`, `pg_stat_user_tables`, `pg_stat_user_indexes`, `pg_stat_activity`, `pg_stat_replication`, replication slots, WAL directory size, partition counts, migration version.
- Repository: migrations 000001–000074, `plans/pg-write-optimization/*`, write-path files `internal/trader/fills.go`, `internal/trader/wallet_event_projector.go`, `internal/copytrade/mark.go`, `internal/database/database.go`, `internal/config/config.go`.

### 2.2 Sources

| Source | Role |
|---|---|
| VPS live queries (2026-12-27) | Authoritative for current production state |
| `go_be_arbitrage/migrations/*.sql` | Schema/migration truth |
| `plans/pg-write-optimization/contract.md` | Historical baseline (pre-optimization) |
| `plans/pg-write-optimization/checkpoints.md` | Phase progress / uncommitted status |
| `scripts/pg_write_opt_phase1_tuning.sql` | Intended Phase 1 tuning (not applied) |
| Code refs in `internal/trader`, `internal/copytrade`, `internal/database`, `internal/config` | Write-path and pool implementation |

### 2.3 Caveats

- All `pg_stat_*` counters are **since the postmaster start** (2026-12-27 11:29:13 UTC), i.e. ~3.4 h at audit time. They are **rates over a short window**, not steady-state proof.
- `pg_stat_database.stats_reset` is NULL (never reset) for this fresh instance — consistent with "new volume".
- No `EXPLAIN (ANALYZE, BUFFERS)` was run; no `pg_stat_statements` data exists (extension not installed). Query-level conclusions are from code inspection and index-usage counters.
- Historical baseline numbers in `contract.md` (527 GB WAL, 78.5 M FPI, 2508 checkpoints, hit ratio 32.68%) describe the **old** pre-optimization instance and must not be treated as current.

## 3. Current infrastructure verification

### 3.1 Host

| Item | Verified value |
|---|---|
| OS | Ubuntu 24.04 |
| CPU | 3 vCPU |
| RAM | 7.8 GiB |
| Swap | none |
| Disk | `/dev/sda1` ext4, 387 GB total / 20 GB used / 368 GB avail |
| VPS IP | 100.77.189.117 |

### 3.2 Services / containers

| Service | Image / version | State | Notes |
|---|---|---|---|
| Postgres | `postgres:16-alpine` (PG 16.16) | 1/1 | Service `arbitrage-postgres-v3-mdupe6`; container created 2026-12-27 12:29 CET |
| Backend | `arbitrage-backend-backend-n4qmof:latest` | 1/1 | Image digest `07b655e6…`; 3 failed tasks 12:10:38–12:11:29 UTC (panic "SIWE domain must not be localhost in release"), then recovered |

### 3.3 Volume / instance lifecycle

- New volume `arbitrage-postgres-v3-mdupe6-data` mounted at `/var/lib/postgresql/data`.
- Postmaster start: 2026-12-27 11:29:13 UTC.
- Container memory limits: 0 (unlimited) — host-level OOM risk must be managed by sizing, not cgroups.

### 3.4 Redis (context only, not part of this DB audit)

- Separate VPS `tracking_trade` instance: `deploy-redis` 1.1 GB RSS, RDB bgsave ~every 5 min (300 MB / 24 s), AOF `everysec`. Noted for capacity context only; not audited here.

## 4. Repository state and already-implemented optimizations

### 4.1 Migration state

- `schema_migrations`: version **74**, `dirty=f` (clean).
- Relevant migrations:
  - `000054`: monthly partitions for `wallet_event` / trades.
  - `000072`: md5-based unique index (`md5(dedup_key), occurred_at`).
  - `000073`: `DROP CONSTRAINT IF EXISTS trader_wallet_event_dedup_key_occurred_at_key` — **wrong name in production, no-op**; legacy index remains.
  - `000074`: weekly `fill_buffer` partitions; retained `trader_fill_buffer_old`.

### 4.2 Phase status (per `plans/pg-write-optimization/checkpoints.md`)

| Phase | Status | Notes |
|---|---|---|
| Phase 1 (tuning SQL) | Code exists, **not applied** to v3 instance | `scripts/pg_write_opt_phase1_tuning.sql`; `postgresql.auto.conf` empty |
| Phase 2 (batching/partitions) | Code in working tree, **uncommitted** | `batchChunkSize=500` UNNEST in `fills.go` (UpsertBufferFills 74–165, UpsertWalletEventsBatch 458–548); MarkStore 5 s/30 s UNNEST (`copytrade/mark.go`); weekly partitions; hash dedup |
| Phase 3 (gaps) | Not implemented | See §7 |

### 4.3 Phase 2/3 gaps (confirmed by code inspection)

- No `retryDeadlock` around fills/events writes.
- Events batch has no in-batch dedup map.
- No dedicated flush queue / backpressure for DB writes (only WSHarvest queue cap 4096 with drop+count).
- `SyncService` has no final flush on shutdown.
- No query/statement timeouts at pool level.
- Pool: `MaxConns=25`, `MinConns=25`, `ConnMaxLifetime=5m`, no `MaxConnIdleTime` (`internal/database/database.go:32–34`, `internal/config/config.go:179–181`).
- `traderSyncWorkers=4` (`internal/app/app.go:579`).
- `WSHarvest` queue cap 4096 drop+count (`internal/trader/wsharvest.go`).
- Retention still invokes row-level `DELETE` on `wallet_event`.
- MarkStore has no dirty tracking (`internal/copytrade/mark.go`).

## 5. Production PostgreSQL verification

### 5.1 Settings (verified, all `pending_restart=f` unless noted)

See `02-database-configuration.md` §1 for the full table. Summary: `shared_buffers=128MB`, `effective_cache_size=4GB`, `work_mem=4MB`, `maintenance_work_mem=64MB`, `wal_buffers=4MB`, `wal_compression=off`, `checkpoint_timeout=300s`, `max_wal_size=1024MB`, `random_page_cost=4`, `effective_io_concurrency=1`, `autovacuum=on`, `autovacuum_max_workers=3`, `max_connections=100`, `track_io_timing=off`. `postgresql.auto.conf` is empty.

### 5.2 WAL / checkpoint (since postmaster start, ~3.4 h)

| Metric | Value |
|---|---|
| `pg_stat_wal` records | 12,726,457 |
| FPI | 211,316 |
| bytes | 3,076,026,098 (~3.08 GB) |
| buffers_full | 217 |
| writes | 132,211 |
| sync | 130,388 |
| `pg_stat_bgwriter` checkpoints_timed | 40 |
| checkpoints_req | 1 |
| checkpoint_write_time | 8,357,108 ms |
| checkpoint_sync_time | 20,647 ms |
| buffers_checkpoint | 244,601 |
| buffers_clean | 97,838 |
| maxwritten_clean | 77 |
| buffers_backend | 169,446 |
| buffers_backend_fsync | 0 |
| buffers_alloc | 207,873 |
| `pg_wal` | 19 files / 304 MB |
| Replication slots | 0 |

Derived: ~0.9 GB WAL/hour (3.08 GB / 3.4 h), 40 timed checkpoints in 3.4 h ≈ one every ~5 min, consistent with `checkpoint_timeout=300s` + `max_wal_size=1GB` being the binding constraint.

### 5.3 IO (`pg_stat_io`)

| Path | Reads/Writes/Evictions/Reuses |
|---|---|
| checkpointer relation writes | 244,928 writes, 9,870 fsyncs |
| bgwriter writes | 98,305 |
| autovacuum worker | 332,236 reads, 22,450 writes, 5,847 evictions, 326,207 reuses |
| client backend | 60,088 reads, 678 writes, 185,205 evictions, 145 reuses |

Interpretation: client backends evict far more than they reuse (185,205 vs 145) — small `shared_buffers` (128 MB) relative to hot data; bgwriter is active but not sufficient to avoid backend writes (169,446 `buffers_backend`).

### 5.4 Cache / connections

| Metric | Value |
|---|---|
| Hit ratio | 99.35% (`blks_hit` 59,454,045 / read 391,878) |
| Active connections | 3 |
| Idle connections | 23 |
| Long transactions > 1 min | 0 |
| Deadlocks | 6 |
| Temp files | 0 |

### 5.5 Tables and indexes (top objects)

| Object | Size | Notes |
|---|---|---|
| `trader_wallet_event_202612` | 452 MB total (heap 132 MB, idx 320 MB) | inserts 503,857; dead 304 |
| `trader_wallet_event_202611` | 123 MB | |
| `trader_wallet_event_202610` | 79 MB | |
| `trader_wallet_event_202609` | 34 MB | |
| `trader_wallet_event_202608` | 21 MB | |
| `trader_wallet_event_202607` | 15 MB | |
| `fill_buffer_2026w52` | 78 MB (heap 41, idx 38) | inserts 277,295; dead 0 |
| `fill_buffer_2026w51` | 36 MB | inserts 125,648 |
| `fill_buffer_2026w49` | 22 MB | inserts 77,894 |
| `fill_buffer_2026w50` | 21 MB | inserts 71,991 |
| `trader_registry` | 7.5 MB | inserts 14,356; updates 202,413; dead 3,379 (~19%); HOT 0.0% |
| `mark_snapshot` | 616 KB | HOT 88.6% (379,722/428,494) |
| `trader_sync_state` | 720 KB | updates 7,225; HOT 0.0% |
| state tables | 480 KB / 360 KB | |
| `position_summary` | 16 KB | |
| `trader_leaderboard_ref` | HOT 98.3% | |
| `trader_period_metrics` | HOT 56.3% | |
| parents | 0 bytes | artifact (XID age 2,147,483,647) |

### 5.6 Indexes on `trader_wallet_event_202612`

| Index | Size | Scans | Notes |
|---|---|---|---|
| `dedup_key_occurred_at_key` (UNIQUE btree (dedup_key, occurred_at)) | 125 MB | 0 | legacy; target of failed migration 000073 drop |
| `venue_id_wallet_address_coin_occ_idx` | 92 MB | 1,642 | |
| `venue_id_wallet_address_occurred_idx` | 64 MB | 0 | candidate drop (DB-010, 72 h window) |
| `md5_occurred_at_idx` (UNIQUE btree (md5(dedup_key), occurred_at)) | 45 MB | 503,858 | hash dedup; keep |
| pkey | 16 MB | | |

### 5.7 Partitioning

- `fill_buffer`: 54 partitions (2025w52 … 2026w53).
- `wallet_event`: 13 partitions (202602 … 202702).
- `trader_fill_buffer_old` exists (legacy).

### 5.8 Health

- Invalid indexes: 0.
- No table with > 10 k dead tuples (max `trader_registry` 3,379).
- XID age: parents artifact 2,147,483,647; real tables max ~134,877 (no wraparound risk).
- Extensions: `pg_stat_statements` 1.10 available, not installed; `pgstattuple` 1.5 available, not installed.

## 6. Discrepancies: baseline vs verified current

### 6.1 Historical baseline (`contract.md`) vs current

| Metric | Historical baseline | Verified current | Verdict |
|---|---|---|---|
| fills size | 20 GB + 16 GB idx | 78 MB (w52) | Different instance / volume |
| events size | 35 GB + 24 GB idx | 452 MB (202612) | Different instance / volume |
| dedup index | 9.8 GB | 125 MB | Different instance / volume |
| WAL | 527 GB | 304 MB (19 files) | Different instance / volume |
| FPI | 78.5 M | 211,316 | Different instance / volume |
| checkpoints | 2,508 | 41 (40 timed + 1 req) | Different instance / volume |
| shared_buffers | 128 MB | 128 MB | Same (untuned) |
| hit ratio | 32.68% | 99.35% | Working set fits now |

Conclusion: the historical baseline describes the old, large instance. Current production is a fresh, small instance. Do **not** size changes from the old numbers; use current measurements and revisit.

### 6.2 Docs/claims vs production

| Claim | Production reality | Impact |
|---|---|---|
| Phase 1 tuning applied | `postgresql.auto.conf` empty; service is v3 | DB-001/DB-002 required |
| Migration 000073 dropped legacy dedup constraint | Constraint name mismatch → no-op; 125 MB index remains | DB-003 required |
| `pg_stat_statements` installed | Available 1.10, not installed | DB-002 required |
| Phase 2/3 code deployed | Code uncommitted in working tree; image digest must be traced | DB-008 required |

## 7. Root cause analysis

1. **Untuned defaults on a fresh volume** (evidence: empty `auto.conf`, service v3 created 2026-12-27). Cause: Phase 1 tuning SQL never applied to the new instance. Impact: 128 MB `shared_buffers`, 1 GB `max_wal_size`, 5 min checkpoints, no WAL compression, no IO timing. → DB-001, DB-002.
2. **Checkpoint/write pressure** (evidence: 40 timed checkpoints in 3.4 h, `checkpoint_write_time` 8.36 s×1000, 169,446 `buffers_backend`). Cause: `max_wal_size=1GB` with ~0.9 GB/h WAL generation and default checkpoint cadence; backends forced to write/evict. → DB-001, DB-013.
3. **Small buffer cache relative to hot data** (evidence: client backends 185,205 evictions vs 145 reuses; hit ratio high only because working set small). Cause: `shared_buffers=128MB` vs 452 MB events + 320 MB indexes. → DB-001.
4. **Legacy dedup index retained** (evidence: 125 MB `dedup_key_occurred_at_key`, scans 0; migration 000073 no-op). Cause: wrong constraint name in migration. → DB-003.
5. **No per-query observability** (evidence: `pg_stat_statements` not installed). Cause: not enabled. → DB-002, DB-015.
6. **Pool over-provisioning + no timeouts** (evidence: `MaxConns=25/MinConns=25`, no `MaxConnIdleTime`, no statement/idle/lock timeouts in `database.go`). Cause: config defaults and missing pool settings. → DB-004.
7. **Ingestion reliability gaps** (evidence: code inspection: no `retryDeadlock`, no in-batch dedup events, no graceful final flush, no backpressure metrics beyond WSHarvest). → DB-005.
8. **MarkStore write amplification** (evidence: `copytrade/mark.go:157–164` upserts all coins every persist interval with no dirty tracking). → DB-006.
9. **Unnecessary writes in hot paths** (evidence: `internal/trader/repository.go:630–638, 881–886`; `fills.go:443–451`; `wallet_event_projector.go:322–333`; `overview_bucket_readmodel_repo.go:313–327`; `mark.go:157–164`). → DB-007.
10. **Queries without partition key** (evidence: `fills.go:364–370, 389–398, 553–557`; `wallet_event_projector.go:108–114, 213–218, 335–341`; `backfill.go:64–68, 104–108`; `tradergroup/activity.go:162–167`). → DB-011.
11. **HOT update failures** (evidence: `trader_registry` HOT 0.0%, `trader_sync_state` HOT 0.0%) likely due to indexes covering updated columns / fillfactor defaults. → DB-012.
12. **Retention via row DELETE** (evidence: code/plan) on `wallet_event` instead of partition drop. → DB-014, DB-017.
13. **Deploy traceability gap** (evidence: Phase 2/3 code uncommitted; 3 backend panic restarts). → DB-008.

## 8. Gap summary → tasks and docs

| Gap | Task ID | Target doc |
|---|---|---|
| Tuning not applied | DB-001 | 02 |
| No pg_stat_statements | DB-002 | 02 |
| Migration 000073 no-op / legacy index | DB-003 | 04 |
| Pool/timeouts | DB-004 | 02 / 06 |
| Ingestion reliability | DB-005 | 04 / 07 |
| MarkStore | DB-006 | 04 / 07 |
| Unnecessary writes | DB-007 | 04 |
| Deploy traceability | DB-008 | 08 |
| Baseline capture | DB-009 | 09 |
| Unused index cleanup | DB-010 | 04 |
| Partition-key queries | DB-011 | 04 / 05 |
| Autovacuum tuning | DB-012 | 05 |
| WAL/checkpoint validation | DB-013 | 05 |
| Partition pre-create/retention | DB-014 | 06 |
| Observability | DB-015 | 09 |
| Reliability/recovery tests | DB-016 | 07 |
| Partition granularity/late events | DB-017 | 06 |
| Historical archive | DB-018 | 06 |
| Architecture A-D | DB-019 | 06 |
| Dedup design validation | DB-020 | 04 |

## 9. Sources and verification commands (compact)

- Host: `uname -a`; `free -h`; `df -h`; `docker service ls`; `docker service inspect …`; `docker inspect …`.
- PG settings: `SHOW …;` / `SELECT name, setting, unit, pending_restart FROM pg_settings WHERE …`.
- `SELECT * FROM pg_stat_wal;`, `pg_stat_bgwriter`, `pg_stat_io`, `pg_stat_database`.
- `SELECT schemaname, relname, n_live_tup, n_dead_tup, … FROM pg_stat_user_tables;`
- `SELECT indexname, idx_scan, pg_size_pretty(pg_relation_size(indexrelid)) FROM pg_stat_user_indexes …;`
- `SELECT version FROM schema_migrations;`
- `SELECT * FROM pg_available_extensions WHERE name IN ('pg_stat_statements','pgstattuple');`
- Repo: `git status` (working tree), migrations list, grep refs above.

## 10. Open items / approvals needed

- Approval to apply Phase 1 tuning to the v3 instance (reload + one restart for `shared_preload_libraries`) — DB-001/DB-002.
- Approval to drop legacy dedup index after duplicate validation — DB-003.
- Decision on `shared_buffers` 1 GB vs 1.5/2 GB (see 02 §3).
- Decision on WAL `max_wal_size` 4 GB vs 8 GB (see 02 §4).
- Confirmation of deployed image provenance vs uncommitted Phase 2/3 code (DB-008).
- No destructive or infra changes were made during this audit.
