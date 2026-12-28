# 10 — Implementation Roadmap

**Date:** 2026-12-27  
**Scope:** Architecture evaluation, phasing, consolidated task checklist, rollout/rollback, and success metrics for the PostgreSQL write-path optimization programme. Companion to `01-current-system-audit.md`, `02-database-configuration.md`, and `09-reliability-and-recovery.md`.  
**Principle:** No production state, migration, or application code is changed by this document.  
**Primary task:** DB-019 (architecture options) and programme coordination for DB-001..DB-020.

## 1. Architecture evaluation

### 1.1 Options

- **Option A — PostgreSQL only (chosen now).** Retain a single PostgreSQL instance as the system of record. Reduce write amplification through tuning, batching, partitioning, index cleanup, and application-level reliability. No new infrastructure.
- **Option B — PostgreSQL + Redis.** Add Redis as an ingestion buffer/backpressure layer and cache. Absorbs bursts and reduces direct DB write pressure.
- **Option C — PostgreSQL + ClickHouse.** Keep PostgreSQL for transactional state; move analytics and long-term aggregates to ClickHouse.
- **Option D — PostgreSQL + Parquet/object storage.** Archive cold partitions to object storage in columnar format; keep hot data in PostgreSQL.

### 1.2 Comparison

| Dimension | A: PG only (chosen) | B: +Redis | C: +ClickHouse | D: +Parquet/object storage |
|---|---|---|---|---|
| Throughput | Medium; bounded by single node and tuning | High burst absorption; DB write rate smoothed | Very high for analytics; OLTP unchanged | High for bulk archive; not for live queries |
| Latency | Low and predictable for OLTP | Low for cached/buffered paths; queue delay possible | Low OLTP; analytics much faster | High restore/query latency for cold data |
| Memory | Bounded by `shared_buffers` + OS cache | Additional Redis RSS and AOF/RDB overhead | Additional ClickHouse memory for merges | Low (object storage) |
| Storage | Single store; partition drops control growth | Redis adds memory-bound copy of hot data | Dual storage; strong compression for analytics | Cheapest long-term storage |
| Cost | Lowest (existing instance) | Additional Redis host/memory | Additional ClickHouse host/storage | Object storage + pipeline cost |
| Complexity | Low (one system, ACID) | Medium (consistency, persistence, failover) | High (dual writes, schema sync, ETL) | Medium-High (archive/restore pipeline) |
| Consistency | Strong (single transactional store) | Weaker unless writes are persisted before ack | Eventual for analytics | Eventual; restore required for access |
| Recovery | Simple: restart service, replay overlap | Redis durability config matters; rebuild possible | More components to restore | Restore from archive is slow |
| Migration | Incremental, in-place | New infra + client changes | New infra + ETL + schema | Archive pipeline + restore tooling |

### 1.3 Thresholds for moving beyond Option A

- **Move to B (Redis) when any of:** sustained commits/s > 100 after Phase 2; WSHarvest drop rate > 1% of accepted batches for 24 h; DB CPU > 80% sustained for 24 h; pool wait time p95 > 50 ms; sync lag grows across consecutive ticks despite tuning.
- **Move to C (ClickHouse) when any of:** analytics/reporting queries p95 > 2 s on PostgreSQL; `trader_wallet_event` storage > 1 TB; more than 12 months of online analytics required; aggregate scans dominate `pg_stat_statements`.
- **Move to D (Parquet/object storage) when any of:** partitions older than 6 months are rarely queried; storage cost dominates; compliance requires multi-year retention; restore latency is acceptable for cold data.

### 1.4 Recommendation

**Stay on Option A now.** The current instance is small (largest table 452 MB), untuned, and has clear, low-risk headroom through tuning, batching, partitioning, and index cleanup. Introducing Redis, ClickHouse, or object storage would add operational complexity and consistency risk before the existing single-node headroom is exhausted. Revisit the thresholds above after Phase 5 measurements.

## 2. Phasing

| Phase | Goal | Primary tasks | Exit gate |
|---|---|---|---|
| Phase 0 | Baseline and verification | DB-008, DB-009 | Deployed image provenance confirmed; baseline sampler output stored; no prod changes |
| Phase 1 | Configuration and observability | DB-001, DB-002, DB-013, DB-015 | Tuning applied and verified; `pg_stat_statements` populated; checkpoint frequency reduced; metrics visible |
| Phase 2 | Index cleanup and dedup validation | DB-003, DB-010, DB-020 | Legacy dedup index dropped only after validation; index-drop evidence recorded; no query regression |
| Phase 3 | Application ingestion and pool hardening | DB-004, DB-005, DB-006, DB-007, DB-011, DB-016 | Pool/timeouts applied; ingestion reliability tests pass; no semantic drift |
| Phase 4 | Autovacuum, partitioning, retention | DB-012, DB-014, DB-017 (part) | Autovacuum HOT improvement; partition drop retention active; dead-tuple churn reduced |
| Phase 5 | Benchmark and validation | DB-009, DB-015, DB-016 | Before/after metrics reported; acceptance criteria met; docs updated |
| Phase 6 | (P2) Partition granularity and archive | DB-017, DB-018, DB-019 | Archive/restore tested; granularity decision recorded; architecture decision updated |

## 3. Consolidated task checklist

| Task ID | Problem | Proposed solution | Priority | Expected impact | Effort | Risk | Dependencies | Acceptance criteria |
|---|---|---|---|---|---|---|---|---|
| DB-001 | PostgreSQL is untuned on the fresh v3 instance; 40 timed checkpoints in 3.4 h; 169,446 backend buffer writes; low cache relative to hot data | Apply settings from `02` §3-§5 via `ALTER SYSTEM` + reload/restart; combine with DB-002 restart | P0 | Fewer checkpoints (target ≤1/10 min), lower backend writes, better cache hit, IO timing visible | Low | Low-Medium (restart window) | DB-002 | `postgresql.auto.conf` populated; `pending_restart=f`; checkpoint frequency ≤1/10 min over 24 h; no errors |
| DB-002 | No per-query attribution; `pg_stat_statements` available 1.10 but not installed | Set `shared_preload_libraries='pg_stat_statements'`, restart, `CREATE EXTENSION`, add baseline sampler | P0 | Query-level attribution for DB-011/DB-015 and regression detection | Low | Low (restart) | Combined with DB-001 | Extension installed in `arbitrage`; view non-empty; sampler running |
| DB-003 | Migration 000073 is a no-op in production (wrong constraint name); legacy 125 MB unique index remains (9.8 GB historical) | Drop the actual legacy index `dedup_key_occurred_at_key` using the correct name, only after DB-020 validation and BE conflict target verified | P1 | Reclaim 125 MB (current) / up to 9.8 GB (historical); lower write/index maintenance | Medium | Medium (requires validation first) | DB-020, DB-002 | Legacy index absent; duplicate behaviour unchanged; index inventory updated |
| DB-004 | Pool is 25/25 with no idle timeout and no statement/idle/lock timeouts | Change to 20 max / 5 min, `ConnMaxIdleTime=5m`, statement 30 s, idle-in-tx 60 s, lock 10 s; add env vars | P0 | Fewer idle connections (23 observed), faster failure on stuck queries | Medium | Medium (long backfill queries) | DB-001 | Pool stats show MaxConns=20, MinConns=5; timeouts enforced; integration tests pass |
| DB-005 | Ingestion reliability gaps: no retry around fills/events writes, no in-batch dedup for events, no graceful final flush, no durable queue/backpressure beyond WSHarvest | Wrap writes with `retryDeadlock`; add in-batch dedup map; add SyncService drain on shutdown; improve backpressure metrics | P1 | Fewer failed batches; deterministic crash recovery; clearer backpressure | Medium-High | Medium | DB-004, DB-016 | Reliability tests pass; no semantic drift; shutdown drain verified |
| DB-006 | MarkStore upserts all coins every persist interval with no dirty tracking (write amplification) | Keep contract D3 all-coins persist every 30 s for `at` freshness; add persist metrics and skipped-persist visibility; evaluate dirty tracking without breaking freshness | P1 | Write visibility; no freshness regression | Low-Medium | Low | DB-015 | Persist debounce holds; cache fallback works; metrics exposed |
| DB-007 | Unnecessary writes in hot paths (repository, fills, projector, overview bucket, mark) | Conditional updates / skip no-op writes where semantics allow | P1 | Reduced write rate and WAL volume | Medium | Medium (semantics) | DB-009 | Integration tests show reduced writes without output change |
| DB-008 | Phase 2/3 code uncommitted; 3 backend panic restarts (SIWE domain) | Commit/trace image digest; verify deployed image matches repo; fix SIWE domain env | P0 | Reproducible deploys; no panic restarts | Low | Low | None | Digest recorded; clean working tree; no panics after restart |
| DB-009 | No baseline capture | Read-only sampler over `pg_stat_*` for ≥1 h (and ≥24 h before Phase 3 decisions) | P0 | Evidence for all acceptance comparisons | Low | Low | DB-002 | Sampler output stored; checkpoint references it |
| DB-010 | Candidate indexes with 0 scans (sync state, trades) | Drop only after `pg_stat_statements` + `EXPLAIN (ANALYZE, BUFFERS)` + benchmark evidence; down migration per index | P1 | Reclaim space; lower maintenance | Medium | Medium (query regression) | DB-002, DB-009 | Evidence recorded; no p95 regression >10% |
| DB-011 | Queries without partition key (fills, projector, backfill, activity) | Add `occurred_at`/`filled_at` predicates so partition pruning applies | P1 | Lower IO; better latency | Medium | Medium | DB-009 | `EXPLAIN` shows pruning; tests pass |
| DB-012 | HOT update ratio 0.0% on `trader_registry` and `trader_sync_state` | Tune fillfactor/autovacuum for hot update tables; adjust autovacuum cost settings | P1 | Fewer dead tuples; lower vacuum churn | Medium | Medium | DB-001 | HOT ratio improvement; no bloat increase |
| DB-013 | Checkpoint/write pressure (40 timed checkpoints in 3.4 h) | Apply max_wal_size/checkpoint settings; monitor 24-72 h; escalate to 8 GB only if sustained WAL >2 GB/h | P1 | Target ~1/15 min checkpoints; lower write time | Low | Low | DB-001 | Checkpoint frequency ≤1/10 min; no errors |
| DB-014 | Partition pre-create and retention still rely on row DELETE for some tables | Ensure current+next partitions; drop old partitions; remove steady-state row DELETE where weekly mode is active | P1 | Lower delete churn; predictable retention | Medium | Medium | DB-001 | Partitions exist; retention drops work; counts consistent |
| DB-015 | No reliability/observability metrics or alerts | Export pool metrics, WSHarvest stats, sync counters, retention results; add dashboards/alerts | P1 | Operational visibility; early detection | Medium | Low | DB-002 | Metrics exposed; alerts documented |
| DB-016 | No scenario-level reliability/recovery tests | Implement matrix in `09` §3 as integration/e2e tests plus documented manual procedures | P1 | Recovery behaviour verified and regression-protected | Medium-High | Low | DB-005, DB-004 | All 12 scenarios covered; duplicate/out-of-order/shutdown tests pass |
| DB-017 | Partition granularity and late events (monthly vs weekly; wallet_event still monthly) | Evaluate weekly partitions for fill_buffer (done in 000074) and wallet_event granularity; improve late-event handling | P2 | Better pruning and retention; fewer long partitions | High | High | DB-014 | Migration up/down passes; pruning verified; late-event tests pass |
| DB-018 | Historical data growth and archive | Archive cold partitions to object storage/Parquet with verified restore | P2 | Lower storage cost; long retention | High | Medium | DB-017 | Archive and restore tested; counts verified |
| DB-019 | Future scaling beyond single PostgreSQL | Evaluate Options A-D with thresholds; record decision | P2 | Informed scaling decision | Low | Low | DB-009 | Decision recorded; thresholds documented |
| DB-020 | Dedup design validation for expression index | Pre-check collisions; verify `ON CONFLICT` inference on PG 16 partitioned index in staging; integration tests | P1 | Safe legacy index drop; dedup correctness | Medium | Medium | DB-002 | Zero collisions; tests pass; evidence recorded |

## 4. Quick wins (highest impact, lowest risk)

1. DB-001 + DB-002 — apply tuning and enable `pg_stat_statements` in one restart window (P0, low effort).
2. DB-008 — commit/trace deployed image and fix SIWE domain (P0, low effort).
3. DB-009 — capture baseline before any change (P0, low effort).
4. DB-004 — harden the pool and add timeouts (P0, medium effort, low risk if backfill paths override timeouts).
5. DB-003 — drop the legacy dedup index after DB-020 validation (P1, medium effort, medium risk).
6. DB-013 — validate checkpoint pressure after tuning (P1, low effort).
7. DB-006 — expose MarkStore persist metrics without changing freshness policy (P1, low effort).
8. DB-011 — add partition keys to queries (P1, medium effort, medium risk).
9. DB-015 — export existing counters (P1, medium effort, low risk).
10. DB-016 — add duplicate-replay and graceful-shutdown tests first (P1, medium effort, low risk).

## 5. Rollout and rollback summary

- **Phases are sequential.** Each phase ends with green tests, an evidence checkpoint in `plans/pg-write-optimization/checkpoints.md`, and a commit before the next phase starts (contract D10).
- **Approval gates:** tuning apply, legacy index drop, weekly partition migration, and any index drop require explicit human approval. No destructive or infra change is made without approval.
- **Restart rule:** Postgres is restarted only with `docker service update --force arbitrage-postgres-v3-mdupe6`; `docker restart` is forbidden.
- **Phase 1:** apply settings → restart → verify; rollback via `ALTER SYSTEM RESET` + restart. No data/schema impact.
- **Phase 2:** deploy normal binary; no schema dependency; rollback = revert commit and redeploy.
- **Phase 3a (dedup):** build expression unique index (old remains) → deploy BE with new conflict target → verify → drop old index. Rollback before drop: revert BE. Rollback after drop: recreate old unique index concurrently first, then revert BE.
- **Phase 3b (fill-buffer weekly):** maintenance window with backend paused → migrate up → deploy weekly-aware BE → verify → resume; keep `trader_fill_buffer_old` until Phase 4. Rollback: pause backend → deploy previous BE → down migration → resume.
- **Phase 3c (index drops):** one migration per index with a down migration that recreates it concurrently.
- **Phase 4/5/6:** measurement, validation, and archive work; no code unless tests/docs fixes.

## 6. Success metrics and exit criteria

Measured against the baseline captured in DB-009, using normalized rates over comparable windows (≥1 h; ≥24 h where noted).

| Metric | Target |
|---|---|
| Commits/s | ≤ 50 after Phase 2 (expected < 30); ≥ 80% reduction overall |
| `wal_sync` (fsync)/s | ≥ 80% reduction after Phase 2 |
| WAL bytes/day | ≥ 30-40% reduction after Phase 1; further after Phase 2/3 |
| FPI/day | ≥ 50% reduction after Phase 1 |
| `buffers_backend` | ≥ 80% reduction after Phase 1 |
| Buffer hit ratio | Material improvement (goal > 80%; report actual) |
| `mark_snapshot` commits | 272/s → ~0.03/s; row versions reduced ≥ 5x |
| Wallet-event dedup index | 9.8 GB → ≤ 3.5 GB; index total materially smaller |
| Fill-buffer row deletes / dead tuples | Steady-state row deletes → ~0; churn down ≥ 90% after Phase 3 |
| Event integrity | 0 lost/duplicate events (unit/integration/e2e + prod spot checks) |
| Query/sync latency | p95 no regression > 10%; sync pass no regression |
| Throughput | No reduction in sync throughput; batched commits without blocking wallet passes |
| Checkpoint frequency | ≤ 1/10 min over 24 h |
| Reliability scenarios | All 12 scenarios in `09` §3 covered and passing |

Exit criteria: all P0 and P1 tasks complete; Phase 5 before/after report published; no open P0 reliability or data-integrity issues.

## 7. Open items and approvals needed

- Approval to apply Phase 1 tuning to the v3 instance (reload + one restart for `shared_preload_libraries`) — DB-001/DB-002.
- Approval to drop the legacy dedup index after duplicate validation — DB-003/DB-020.
- Decision on `shared_buffers` final (1 GB recommended in `02` §3, but contract D2 specifies 2 GB; reconcile before apply) — DB-001.
- Decision on `max_wal_size` final (4 GB recommended) — DB-001/DB-013.
- Confirmation of deployed image provenance vs uncommitted Phase 2/3 code — DB-008.
- Confirmation of upstream fill replayability and retention window — DB-005/DB-016 (see `09` §7).
- Decision on WSHarvest dropped-batch alerting threshold and dashboard ownership — DB-015.
- Decision on whether `SyncService` gets a bounded drain window on shutdown — DB-005/DB-016.
- No destructive or infra changes were made during this audit.

## 8. Consolidated task checklist (short form)

| Task ID | Problem | Proposed solution | Priority | Expected impact | Implementation effort | Risk level | Dependencies | Acceptance criteria |
|---|---|---|---|---|---|---|---|---|
| DB-001 | Untuned PostgreSQL; checkpoint/write pressure | Apply tuning via ALTER SYSTEM + reload/restart | P0 | Fewer checkpoints, better cache | Low | Low-Medium | DB-002 | auto.conf populated; pending_restart=f; checkpoint freq ≤1/10 min |
| DB-002 | No per-query attribution | Enable pg_stat_statements + sampler | P0 | Query attribution | Low | Low | DB-001 | Extension installed and populated |
| DB-003 | Migration 000073 no-op; legacy dedup index remains | Drop correct legacy index after validation | P1 | Reclaim 125 MB (current) | Medium | Medium | DB-020, DB-002 | Legacy index absent; no duplicate behaviour change |
| DB-004 | Pool 25/25, no timeouts | Pool 20/5 + timeouts + env vars | P0 | Fewer idle conns; fail fast | Medium | Medium | DB-001 | Pool stats and timeouts verified |
| DB-005 | Ingestion reliability gaps | retryDeadlock, in-batch dedup, drain, backpressure | P1 | Fewer failed batches; crash recovery | Medium-High | Medium | DB-004, DB-016 | Reliability tests pass |
| DB-006 | MarkStore all-coins persist, no dirty tracking | Keep D3 policy; add metrics | P1 | Write visibility; no freshness regression | Low-Medium | Low | DB-015 | Debounce and fallback verified |
| DB-007 | Unnecessary hot-path writes | Conditional/skip no-op writes | P1 | Lower writes/WAL | Medium | Medium | DB-009 | Reduced writes, same outputs |
| DB-008 | Uncommitted code; panic restarts | Commit/trace digest; fix SIWE domain | P0 | Reproducible deploys | Low | Low | None | Digest recorded; no panics |
| DB-009 | No baseline | Read-only sampler ≥1 h/24 h | P0 | Evidence for acceptance | Low | Low | DB-002 | Sampler output stored |
| DB-010 | 0-scan candidate indexes | Proof-gated drops with down migrations | P1 | Reclaim space | Medium | Medium | DB-002, DB-009 | Evidence recorded; no p95 regression |
| DB-011 | Queries without partition key | Add occurred_at/filled_at predicates | P1 | Pruning; lower IO | Medium | Medium | DB-009 | EXPLAIN shows pruning |
| DB-012 | HOT ratio 0.0% on hot tables | Fillfactor/autovacuum tuning | P1 | Fewer dead tuples | Medium | Medium | DB-001 | HOT ratio improvement |
| DB-013 | Checkpoint pressure | Sizing + 24-72 h validation | P1 | ~1/15 min checkpoints | Low | Low | DB-001 | Checkpoint freq ≤1/10 min |
| DB-014 | Partition/retention row deletes | Ensure + drop partitions; remove steady-state deletes | P1 | Lower delete churn | Medium | Medium | DB-001 | Retention drops work |
| DB-015 | No metrics/alerts | Export counters; dashboards/alerts | P1 | Visibility | Medium | Low | DB-002 | Metrics exposed |
| DB-016 | No recovery scenario tests | Matrix in 09 §3 as tests/procedures | P1 | Recovery verified | Medium-High | Low | DB-005, DB-004 | All 12 scenarios covered |
| DB-017 | Partition granularity/late events | Evaluate weekly wallet_event; improve late handling | P2 | Better pruning/retention | High | High | DB-014 | Migration up/down; late-event tests |
| DB-018 | Historical data growth | Archive cold partitions; verify restore | P2 | Lower storage cost | High | Medium | DB-017 | Archive/restore tested |
| DB-019 | Future scaling | Evaluate A-D; record decision | P2 | Informed decision | Low | Low | DB-009 | Decision recorded |
| DB-020 | Dedup design validation | Collision pre-check; staging ON CONFLICT verify | P1 | Safe legacy drop | Medium | Medium | DB-002 | Zero collisions; tests pass |