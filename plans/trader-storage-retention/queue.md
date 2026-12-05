# Queue — trader-storage-retention

Contract version: v1.0
Execution: sequential groups. Commit + verify between groups. C on hold.

## Batch A (active) — Group A: retention gap + windows + config (L2)
Status: dispatched
Scope (contract §3):
1. `internal/storage/retention_service.go`: `CleanupTraderFillBuffer` + `RetentionResult.TraderFillBuffer` + `RetentionConfig.TraderFillBufferMaxAge` + wire into `RunFullCleanup`.
2. `internal/app/app.go`: add `trader_fill_buffer` to retention log fields.
3. `internal/trader/sync.go`: `PurgeRetention` default 60d → 14d.
4. `internal/storage/retention_service.go` `DefaultRetentionConfig`: trades 60→30d, wallet_event 90→30d, fill_buffer 14d.
5. `internal/config/config.go` + `internal/app/app.go` + `internal/storage/handler.go`: env-driven retention durations + `SyncOptions.PurgeRetention` (defaults per D2).
6. Tests: unit (cleanup SQL, defaults, env parsing), integration (fill_buffer cleanup window), `docs/TESTPLAN.md`.

Acceptance: §3.4 + §8 (Group A).

## Batch B (blocked on A commit) — Group B: partitioning (L3)
Migration 000054 + partition-drop retention + constraint/index adjustments + parity tests.

## Batch C (hold) — deferred
