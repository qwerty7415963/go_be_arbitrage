# Checkpoints — pg-write-optimization (contract v1.0)

## Impl checkpoint — Phase 1 (B1)

- Feature: `pg-write-optimization`
- Contract version: v1.0
- Branch: `dev` (working tree has unrelated uncommitted strategy-bot work; untouched)
- Commit SHA: `804692a` (`perf(db): apply phase 1 postgres tuning and baseline`)
- Files changed/added:
  - `docs/SYSTEM_DESIGN.md`, `docs/BE_ARCHITECTURE.md` (Phase 1 tuning + observability/ops note)
  - `scripts/pg_write_opt_phase1_tuning.sql`
  - `scripts/pg_write_opt_sampler.sql`
  - `plans/pg-write-optimization/evidence/phase1/phase1-pre.txt`
  - `plans/pg-write-optimization/evidence/phase1/phase1-post-config.txt`
  - `plans/pg-write-optimization/evidence/phase1/phase1-post.txt`
  - `plans/pg-write-optimization/{contract,queue,sessions,checkpoints}.md`
- Endpoints implemented: none (no API/Go-code/schema changes)
- Tests run: ops verification only (no Go tests applicable):
  - `SHOW` of all 23 params = D2 values; `pg_stat_statements` 1.10 preloaded; `synchronous_commit=on`, `work_mem=4MB` unchanged.
  - Quick health: `SELECT now(), pg_is_in_recovery()` → f; `venues=4`, `trader_registry=292,976`, `trader_sync_state=292,976`; `SELECT 1 FROM trader_wallet_event_202612 LIMIT 1` OK.
  - Integrity after restart incident (see below): `pg_amcheck --heapallindexed` on `venues`, `mark_snapshot`, `trader_wallet_event_state`, `trader_wallet_cycle_state`, `trader_position_summary`, `trader_sync_state` → exit 0; `pg_amcheck -s pg_catalog` → exit 0; `pg_index` invalid indexes = 0 rows; invalid constraints = 0 rows; `pg_controldata`: `in production`, latest checkpoint 05:25:21 UTC.
  - Host: RAM 5.6GiB used / 2.2GiB available, shared 2.1GiB; disk 108G used / 279G free.

Pre/post metrics (60s sample; see evidence files):
| Metric | Pre | Post run 1 | Post run 2 |
|---|---:|---:|---:|
| WAL MB/s | 1.1 | 0.4 | 0.2 |
| WAL FPI/s | 142.46 | 73.95 | 46.67 |
| `buffers_backend`/s | 274.0 | 0.0 | 0.0 |
| Window hit ratio | 55.28% | 99.88% | 99.91% |
| `wal_sync`/s | 293.8 | 357.5 | 231.5 |
| Commits/s | 1043.9 | 879.3 | 448.2 |

### Incident — duplicate postmaster during restart (2026-12-24 UTC)

- Worker ran `docker restart` on the Swarm task container `62466c7f605a` (old task `k50iegk1rrwi8cw4jnt09nw2q`).
- Old container shut down 05:25:09.947, restarted 05:25:14.055, ready 05:25:14.130 (`postmaster_start_time=05:25:14.077132+00`).
- Swarm simultaneously created replacement task container `d7dd4d584323` (task `u8tdftjtrcazgu4un26faab61`): created 05:25:16, started 05:25:18.77, postmaster started 05:25:20.249, ready 05:25:22.096.
- Both containers mounted the same volume `arbitrage-postgres-mpxl0x-data`; both answered `psql` at ~05:25:34; overlap ≈ 05:25:20–05:25:47/49 (~29–30s). Old container was `docker kill`ed (exit 137) ~05:25:49 and removed.
- New instance startup log: `database system was interrupted; last known up at 2026-12-24 05:25:14 UTC`, crash recovery/checkpoint at 05:25:21–22; app saw DNS/startup errors 05:25:13–05:25:22.
- Old container logs were not captured during overlap; old container removed. It had no normal app traffic (Swarm endpoint had moved to new task); risk of concurrent writes cannot be fully excluded.
- Actual writes after recovery look normal (append-only ingestion continuing; errors are pre-existing `no partition of relation trader_wallet_event` bursts). Integrity checks above pass for catalogs + small critical tables. **Residual risk:** full heap/index verification of 36GB/20GB hot partitions not run online; recommend `pg_amcheck` on hot partitions in a low-traffic window and monitoring for page/WAL errors.
- Corrective action: `scripts/pg_write_opt_phase1_tuning.sql` and `docs/SYSTEM_DESIGN.md` updated — never `docker restart` a Swarm task; restart via `docker service update --force arbitrage-postgres-mpxl0x` (or Dokploy), then verify exactly one task/postmaster.
- Other observations: `pg_stat_statements` initially raised `invalid byte sequence for encoding UTF8: 0x00` on read; `pg_stat_statements_reset()` fixed it (root cause unknown; monitor). Temporary logging `log_min_duration_statement=500ms` stays until Phase 4.

### Known risks / open questions

- Verify full integrity of hot partitions at low traffic (optional but advised after incident).
- `docker restart` hazard noted; future DB restarts must use Swarm/Dokploy orchestration.
- RAM headroom: 2.2GiB available after shared_buffers=2GB; monitor during longer measurement.
- Phase 2 not dispatched until B1 verified + committed.

## Impl checkpoint � Phase 2 (B2)

- Feature: pg-write-optimization
- Contract version: v1.0
- Branch: dev (unrelated strategy-bot work untouched)
- Commit SHA: not committed (pending human verification/approval)
- Phase 2 files: internal/copytrade/mark.go, mark_test.go, mark_integration_test.go; internal/trader/equity.go, fills.go, partitions.go, repository.go, sync.go, sync_integration_test.go, wallet_event_projector.go; internal/trader/phase2_write_integration_test.go (compile fix).
- Tests: gofmt clean; go vet clean; go test -short -count=1 ./internal/trader/... ./internal/copytrade/... PASS; integration compile PASS (DB unavailable).
- Known limits: Docker/PostgreSQL unavailable in this env; integration/e2e not executed. Strategy-bot changes untouched.


## Impl checkpoint - Phase 3 (B3)

- Feature: pg-write-optimization
- Contract version: v1.0 (phase3-contract.md v1.0)
- Branch: dev (unrelated strategy-bot work untouched)
- Commit SHA: not committed (pending human verification/approval)
- Files changed:
  - migrations/000072_wallet_event_dedup_hash_index.up.sql + .down.sql
  - migrations/000073_wallet_event_drop_old_dedup_index.up.sql + .down.sql
  - migrations/000074_fill_buffer_weekly_partitions.up.sql + .down.sql
  - internal/trader/fills.go (ON CONFLICT target; UpsertBufferFills weekly ensure)
  - internal/trader/partitions.go (weekStartUTC, weekKey, ensureTraderWeeklyPartition)
  - internal/storage/partitions.go (weekly ensure/drop + helpers)
  - internal/storage/retention_service.go (fill buffer row DELETE removed from RunFullCleanup)
  - docs/TESTPLAN.md, plans/pg-write-optimization/queue.md
- D5 collision pre-check SQL (not run - DB unavailable):
  SELECT 1 FROM trader_wallet_event GROUP BY md5(dedup_key), occurred_at HAVING count(*) > 1 LIMIT 1;
- 3A: expression unique index trader_wallet_event_dedup_hash_uidx on ((md5(dedup_key)), occurred_at); old unique constraint dropped in 000073.
- 3B: trader_fill_buffer converted to weekly partitions (ISO week YYYYwWW, Monday UTC); old table kept as trader_fill_buffer_old; retention partition-drop only, no row DELETE.
- 3C: proof-gated index drops deferred pending pg_stat_statements >=72h evidence; no index dropped; companion (event_type, occurred_at) not added without evidence.
- Tests: gofmt clean; go vet clean; go build ./... PASS; go test -short -count=1 ./internal/trader/... ./internal/storage/... ./internal/copytrade/... (run below).
- DB unavailable in this env: integration/e2e/migration up-down-up not run; migration SQL not executed. No fabricated evidence.
- Rollback: down migrations provided; BE revert ordering documented in contract.


## T0 post-tuning baseline (2026-12-28 13:27 UTC, 60s sampler)

- Feature: pg-write-optimization
- Evidence: plans/pg-write-optimization/evidence/T0_2026-12-28_vps100_sampler.txt, plans/pg-write-optimization/evidence/T0_2026-12-28_vps100_host.txt
- DB-008 provenance: plans/pg-write-optimization/evidence/T0_2026-12-28_vps100_provenance.txt
- Sampler window: 2026-12-28 13:25:18 -> 13:26:18 UTC (60.07s); postmaster start 2026-12-28 04:58:33 UTC.

Key numbers (60s):
| Metric | Value |
|---|---:|
| WAL delta | 13,696,992 B = 0.2 MB/s (approx 0.7 GB/h) |
| wal_records | 67,759 |
| FPI | 1,375 |
| wal_buffers_full | 0 |
| bgwriter backend | 572 |
| bgwriter clean | 51 |
| bgwriter checkpoint | 2,221 |
| bgwriter alloc | 1,137 |
| maxwritten_clean | 0 |
| checkpoints timed | 0 |
| checkpoints req | 0 |
| db commits | 8,766 |
| db rollback | 18 |
| blks_read | 1,039 |
| blks_hit | 377,131 |
| window hit ratio | 99.7253% |
| cumulative hit ratio | 95.9777% |
| tup_ins | 15,644 |
| tup_upd | 4,504 |
| tup_del | 3 |
| temp_files | 0 |
| deadlocks | 0 |
| conns | 6 |
| active | 1 |
| idle_in_tx | 0 |
| lock_waiters | 0 |
| host load | 1.22/1.71/1.89 on 3 vCPU |
| mem avail | 2,818 MB of 7,941 |
| disk | 34G/387G (9%) |
| iostat | iowait up to 10.95% first sample then idle |

Note: 4.34h cumulative window (05:22 -> 09:42 UTC) showed 2.08 GB/h WAL, 0 requested checkpoints.
