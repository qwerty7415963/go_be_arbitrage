# hl-rate-budget — Checkpoints

## Impl checkpoint — BE

- Feature: hl-rate-budget
- Contract version: v1.0 (approved 2026-12-04)
- Branch: dev
- Commit SHA: `081b58d` (core: "add HL rate budget, shared caches, and graceful DB fallback") + follow-ups; checkpoint commit pending
- Status: **IMPLEMENTED** — all six workstreams present (no new code needed in this pass; verified/closed here).

### Workstream status

| W | Status | Evidence |
|---|---|---|
| W1 batch DB-only | DONE | startup log `internal/app/app.go:420-425`; `internal/trader/batch_conformance_integration_test.go` |
| W2 shared cache + SWR | DONE | `internal/trader/portfolio_cache.go`; `WithCacheConfig`/`WithPortfolioCacheTTL` (`app.go:300,352`); tests `portfolio_cache_test.go`, `ondemand_cache_test.go`, `watcher_bootstrap_cache_test.go` |
| W3 sync→live reuse + DB fallback | DONE | `WithLiveCache` (`app.go:351`), `WithDBFallbackMaxAge` (`app.go:301`); `metrics_source="synced"` + `GetPeriodMetrics` fallback (`ondemand_service.go:897-1165`); `db_fallback_integration_test.go` |
| W4 global weighted budget | DONE | `internal/hyperliquid/budget.go` (`Budget`, `Acquire`, `Report429`, priority); `NewBudget` wired to both clients (`app.go:294-296`); `budget_test.go`; runtime "429 global pause" logs |
| W5 tiered lookback + cold cadence | DONE | `FullLookbackHot/Default`, `PortfolioColdInterval` (`app.go:493-504`, `sync.go:22,43,340`); config keys `ARBITRAGE_SYNC_FULL_LOOKBACK_*`, `..._COLD_INTERVAL` |
| W6 WS sub cap + userFills snapshot | DONE | `SetMaxSubsPerConn`/`WithUserSubCap` (`app.go:315,318`), `watcher.go` cap + priority-exempt eligibility (`:263-321`); `userstream.go` userFills snapshot seeding (`snapshotsConsumed`, `:~665-690`); `userstream_snapshot_test.go` |

### Config (§4 keys)
All present with contract defaults/bounds in `internal/config/config.go:239-251` (`HL_BUDGET_*`, `HL_PORTFOLIO_CACHE_*`, `HL_CACHE_MAX_WALLETS`, `HL_BOOTSTRAP_CACHE_TTL`, `HL_WS_MAX_USER_SUBS`, `HL_DB_FALLBACK_MAX_AGE`, `ARBITRAGE_SYNC_FULL_LOOKBACK_HOT/DEFAULT`, `..._PORTFOLIO_COLD_INTERVAL`).

### Verified now
- `go build ./...` → PASS
- `go vet ./...` → PASS
- `go test -short -count=1 ./internal/hyperliquid/...` → PASS
- `go test -short -count=1 ./internal/trader/ -run 'Budget|Portfolio|Cache|Fallback|Lookback|Snapshot|SWR|Conformance'` → PASS

### Not run here
- Integration (`-tags=integration`) and E2E: the integration tests use the shared dev DB `postgres://test:test@localhost:5433/arbitrage_test`. Running them against the live dev DB risks churn/collisions, so they were not executed in this pass. Relevant specs exist: `batch_conformance_integration_test.go`, `db_fallback_integration_test.go`, `portfolio_cache_test.go`, `budget_test.go`, `userstream_snapshot_test.go`. Recommend running them in CI or an isolated DB (`make test-integration`).

## QA checkpoint — hl-rate-budget

- Contract version: v1.0
- Conformance mock vs real BE: N/A (no wire/API change)
- Gates:
  - type-check: n/a (BE)
  - lint: `go vet ./...` PASS
  - format: n/a
  - unit: PASS (hyperliquid + trader rate-budget packages)
  - build: PASS
  - integration/e2e: not executed here (shared DB) — specs present; run in CI/isolated DB
- Product: PASS for implemented scope (unit-verified); runtime 429s persist as expected — the budget reduces and applies a global pause on `Retry-After`, but the contract explicitly does not guarantee per-address elimination.
- Env: OK
- Risk review files: concurrency (budget/pacer), caching.
- Known risks / open items (contract §11, non-blocking):
  - Exact HL WS per-connection subscription cap; `Retry-After` presence/format; per-address limits (unverified).
  - Optional Redis-backed budget interface (v1 in-process default) — not implemented (optional).
  - `is_partial` for `ALL` when first-pass < 365d — deferred, not in v1.
