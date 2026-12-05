# Queue — trader-storage-retention

Contract version: v1.0
Execution: sequential groups. Commit + verify between groups. C on hold.

## Batch A — Group A: retention gap + windows + config (L2)
Status: DONE — verified + committed `ea89e1b`
Scope (contract §3):
1. `internal/storage/retention_service.go`: `CleanupTraderFillBuffer` + `RetentionResult.TraderFillBuffer` + `RetentionConfig.TraderFillBufferMaxAge` + wire into `RunFullCleanup`.
2. `internal/app/app.go`: add `trader_fill_buffer` to retention log fields.
3. `internal/trader/sync.go`: `PurgeRetention` default 60d → 14d.
4. `internal/storage/retention_service.go` `DefaultRetentionConfig`: trades 60→30d, wallet_event 90→30d, fill_buffer 14d.
5. `internal/config/config.go` + `internal/app/app.go` + `internal/storage/handler.go`: env-driven retention durations + `SyncOptions.PurgeRetention` (defaults per D2).
6. Tests: unit (cleanup SQL, defaults, env parsing), integration (fill_buffer cleanup window), `docs/TESTPLAN.md`.

Acceptance: §3.4 + §8 (Group A).

## Batch B — Group B: partitioning (L3)
Status: DONE — verified (build/vet/unit/integration/migration up-down-up) + committed

## Batch C — closed (not implemented)
Re-assessed after B: money-precision + id-normalization rejected (risk); dedup_key hash not reversible. Remaining work is operational reclaim (pg_repack/VACUUM, autovacuum tuning, index review). See contract §5.
