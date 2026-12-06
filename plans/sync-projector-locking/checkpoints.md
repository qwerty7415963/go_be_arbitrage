# sync-projector-locking — Checkpoints

## Impl checkpoint — BE

- Feature: sync-projector-locking
- Contract version: v1.0
- Branch: dev
- Commit SHA: pending (human commit)
- Files changed (BE):
  - `internal/trader/overview_bucket_projector.go` — Fix 1: removed the long-lived transaction; session-level advisory lock (`pg_try_advisory_lock`/`pg_advisory_unlock`) on a dedicated acquired connection; watermark read + rebuild run autocommit.
  - `internal/trader/sync.go` — Fix 2: `isDeadlockError` + `retryDeadlock(ctx,3,…)`; wrapped projection/recompute/equity/purge/positions writes.
  - `internal/trader/sync_test.go` — retry/deadlock unit tests.
  - `internal/trader/overview_bucket_projector_test.go` — session-lock SQL test.
- Endpoints implemented: none (no API change).
- Tests run:
  - `go build ./...` → PASS
  - `go vet ./...` → PASS
  - `go test -short -count=1 ./internal/trader/...` → PASS (`ok … 14.3s`; `-race` unavailable: no C compiler)

## QA checkpoint — sync-projector-locking

- Contract version: v1.0
- Conformance mock vs real BE: N/A (no API change)
- Gates:
  - type-check: n/a (BE)
  - lint: `go vet` PASS
  - format: n/a
  - unit: PASS
  - build: PASS
  - e2e: runtime verification PASS (below)
- Product: **PASS**
  - Triggered a full projector rebuild → `trader_bucket_projector_state.refresh_status='ready'`, no `last_error`, duration ≈ 104,575 ms.
  - During the rebuild: `idle in transaction = 0`, `max xact age ≈ 0s`, `lock waiters = 0`; session advisory lock held then released (`advisory_locks=0` after).
  - `traders/search` 200 (~150–230ms), `public/venues` 200 (4), `traders/overview` 200 throughout — no lock pile-up.
  - BE log: 0 panic/FATAL.
- Env: OK
- Risk review files: concurrency (advisory lock + deadlock retry), DB (no migration).
- Known risks / notes:
  - Account-bucket rebuild is heavy (~105s) though non-blocking; a performance follow-up could shard/bound it (not required).
  - Hyperliquid `429` observed is owned by `plans/hl-rate-budget` (separate).
