### Impl checkpoint - go_be_arbitrage

- Feature: hl-rate-budget (W1-W6: rate budget, shared caches/SWR, sync reuse, sync scope, WS bootstrap)
- Contract version: v1.0
- Branch: dev
- Commit SHA: pending
- Files changed:
  - `internal/hyperliquid/budget.go` (new)
  - `internal/hyperliquid/budget_test.go` (new)
  - `internal/hyperliquid/client.go`
  - `internal/hyperliquid/clearinghouse.go`
  - `internal/hyperliquid/tabs.go`
  - `internal/hyperliquid/leaderboard.go`
  - `internal/hyperliquid/live.go`
  - `internal/hyperliquid/userstream.go`
  - `internal/hyperliquid/userstream_snapshot_test.go` (new)
  - `internal/hyperliquid/wstrades.go`
  - `internal/trader/ondemand.go` (per-key TTL, fetchedAt accessors, setIfFresher, cacheable fetch)
  - `internal/trader/ondemand_cache_test.go` (new; slice single-flight + degraded skip-cache)
  - `internal/trader/repository.go` (B1 updated_at select)
  - `internal/trader/repository_integration_test.go` (B1 updated_at expectation)
  - `internal/trader/portfolio_cache.go` (new)
  - `internal/trader/portfolio_cache_test.go` (new)
  - `internal/trader/service.go` (W2/W3 cache+fallback; detail DB fallback)
  - `internal/trader/ondemand_service.go` (performance DB fallback)
  - `internal/trader/hl_userstream_sink.go` (W6 snapshot forwarding - review fix)
  - `internal/trader/live_performance.go` (shared portfolio read; usable-series helper)
  - `internal/trader/live_performance_test.go` (usable-series unit test)
  - `internal/trader/detail_live_test.go` (new; Detail live status/fallback unit tests)
  - `internal/trader/live_universe.go` (bounded eviction hook)
  - `internal/trader/hl_adapter.go` (raw portfolio snapshot seam)
  - `internal/trader/sync.go` (W3 publisher, W5 lookback/cadence, positions gate restored)
  - `internal/trader/watcher.go` (W2 bootstrap cache, W6 snapshot seed/sub cap, H4 teardown serialization, M1 fill merge)
  - `internal/trader/watcher_teardown_test.go` (new; H4 subscribe/teardown leak test)
  - `internal/hyperliquid/live_retry_test.go` (new; M5 interactive retry)
  - `internal/hyperliquid/userstream_test.go` (H5 reconnect-unsubscribe test)
  - `internal/trader/userstream_sink_test.go` (new; real UserStream->sink->watcher path)
  - `internal/trader/watcher_bootstrap_cache_test.go` (new)
  - `internal/trader/batch_conformance_integration_test.go` (new)
  - `internal/trader/db_fallback_integration_test.go` (new/extended)
  - `internal/trader/live_universe_test.go`, `internal/trader/sync_test.go` (test extensions)
  - `internal/config/config.go`, `internal/config/config_test.go`
  - `internal/app/app.go` (budget/cache/sync wiring, W1 startup policy log)
  - `docs/TESTPLAN.md`
- Endpoints implemented: none (no new/removed/reshaped endpoints or DTOs; behavior-only changes per sections 2/3)
- Screens/components (FE): n/a (BE-only; FE mirror not edited)
- Tests run:
  - `go vet ./...` -> PASS
  - `go build ./...` -> PASS
  - `go test -short -count=1 ./internal/hyperliquid/... ./internal/trader/... ./internal/config/... ./internal/app/...` -> PASS (hyperliquid, trader, config ok; app no test files)
  - Review follow-up unit checks: `go test -short -count=1 -run "TestHyperliquidUserStreamSink|TestPositionsSyncEligible|TestHasUsableLiveSeries" ./internal/trader/...` -> PASS
  - Detail status fix: `go vet ./...` -> PASS; `go build ./...` -> PASS; `go test -short -count=1 ./internal/trader/...` -> PASS (includes `TestBuildLiveDetail_*`)
  - `go test -short -race -count=1 ./internal/hyperliquid/... ./internal/trader/...` -> NOT RUN: `-race requires cgo`; no gcc/CGO toolchain in this Windows environment
  - `go test -tags=integration -count=1 -run "TestHandler_BatchReadsIssueZeroHLCalls|TestRepo_LiveDBFallback|TestRepo_DegradedLiveSnapshotFallback|TestSync_WarmsPortfolioCache" ./internal/trader/...` -> BLOCKED: PostgreSQL `arbitrage_test` at localhost:5433 unreachable (connection refused); tests compile but cannot run without DB
  - `go test -tags=integration -count=1 -run "NoSuchTest_CompileOnly" ./internal/trader/...` -> PASS (integration-tagged tests compile)
  - E2E (`go test -tags=e2e`) -> NOT RUN (needs live servers/DB)
  - Swagger: no annotations/endpoints changed; no `swag init` run (expected no output change)
- Review follow-up fixes:
  1. W6 end-to-end: `HyperliquidUserStreamSink` now implements `OnUserFillsSnapshot` and forwards to `WatcherManager`; `TestHyperliquidUserStreamSink_ConsumesSnapshot` drives a real `hyperliquid.UserStream` frame through the production sink into the watcher (kept the fake-sink test).
  2. W3 degraded snapshots: Detail falls back to `dbFallbackMetrics` when the live snapshot has nil metrics or `DataStatus=DataError` (also when the snapshot is empty). Performance falls back only when there is no usable live equity/series (`hasUsableLiveSeries`); otherwise it keeps the live equity and marks metrics `data_status=error`. Added `TestRepo_DegradedLiveSnapshotFallback` (integration; DB-blocked here) and `TestHasUsableLiveSeries`.
  3. W5 positions regression: restored the original gate via `positionsSyncEligible` - positions fetch only when `BackfillCompletedAt != nil` and the wallet is hot; the new `hot` value still drives portfolio cadence. Added `TestPositionsSyncEligible`.
  4. Detail live status: DB fallback is attempted only for a non-nil degraded payload (`snap.Metrics != nil && DataStatus=DataError`); when no fresh DB row exists the live payload is returned with `DataStatus=DataError` (no false ready). `snap.Metrics == nil` on the ALL equity-only success path stays `DataReady` and never falls back. Extracted `buildLiveDetail` and added `TestBuildLiveDetail_DegradedNoDB`, `TestBuildLiveDetail_AllEquityOnlyReady`, `TestBuildLiveDetail_DegradedWithDBFallback`.
- Evidence:
  - `git diff --stat -- internal/hyperliquid internal/trader internal/config internal/app docs/TESTPLAN.md` (includes pre-existing unrelated worktree edits in shared files; this feature's files are listed above):
    ```
    docs/TESTPLAN.md                               | 108 +++++++
    internal/app/app.go                            |  73 ++++-
    internal/config/config.go                      |  87 +++++-
    internal/config/config_test.go                 |  78 ++++
    internal/hyperliquid/clearinghouse.go          |  12 +-
    internal/hyperliquid/client.go                 |  71 ++++-
    internal/hyperliquid/leaderboard.go            |  14 +-
    internal/hyperliquid/live.go                   |  76 +++--
    internal/hyperliquid/tabs.go                   |  22 +-
    internal/hyperliquid/userstream.go             | 173 ++++++++--
    internal/hyperliquid/userstream_test.go        |  56 ++++
    internal/hyperliquid/wstrades.go               |   7 +-
    internal/trader/hl_adapter.go                  |   6 +
    internal/trader/hl_userstream_sink.go          |   9 +
    internal/trader/live_performance.go            |  66 ++++-
    internal/trader/live_performance_test.go       |  25 ++
    internal/trader/live_universe.go               |   2 +-
    internal/trader/live_universe_test.go          |   7 +
    internal/trader/ondemand.go                    |  90 +++++-
    internal/trader/ondemand_service.go            |  86 +++++-
    internal/trader/repository.go                  |   5 +-
    internal/trader/repository_integration_test.go |   3 +
    internal/trader/service.go                     | 177 ++++++++++--
    internal/trader/sync.go                        | 198 +++++++++++--
    internal/trader/sync_test.go                   |  80 +++++
    internal/trader/watcher.go                     | 384 +++++++++++++++++++++----
    26 files changed, 1723 insertions(+), 192 deletions(-)
    ```
    plus new untracked files `budget.go`, `portfolio_cache.go`, `userstream_sink_test.go`, `detail_live_test.go`, `ondemand_cache_test.go`, `watcher_teardown_test.go`, `live_retry_test.go`, and their tests/integration tests.
  - Key file paths: `internal/hyperliquid/budget.go`, `internal/trader/portfolio_cache.go`, `internal/trader/hl_userstream_sink.go`, `internal/trader/watcher.go`, `internal/trader/sync.go`, `docs/TESTPLAN.md`.
- Known risks:
  - Race detector not executed (no cgo/gcc); concurrency reviewed manually (single-flight, bounded queue/maps, mutex ordering).
  - Integration/e2e not executed (DB unavailable at localhost:5433); integration tests compile under `-tags=integration`.
  - W4 budget replaces the adaptive pacer floor when `HL_BUDGET_ENFORCE=true`; `HL_BUDGET_ENFORCE=false` keeps legacy pacing, including "unpaced" portfolio/leaderboard calls (they skip admission when no budget is wired).
  - Redis-backed budget (`HL_BUDGET_REDIS_URL`) is config-only in v1; in-process Budget is the implementation (contract allows optional).
  - Fills cache is shared between the fills tab and watcher bootstrap; watcher seeds only the newest 200 rows into its snapshot while caching the full set.
  - `HL_CACHE_MAX_WALLETS` bounds total wallet-key entries across universe/portfolio/bootstrap families (stricter than a pure per-family count).
  - First-pass `ALL` history for non-hot wallets can be <365d (W5 documented in TESTPLAN; no `is_partial` change in v1).
  - 429 Retry-After format is handled for delta-seconds and HTTP-date; upstream behavior when the header is absent falls back to pacer/backoff (contract open question).
- Open questions:
  - Exact HL per-connection WS subscription cap remains unverified; we enforce both the watcher-level cap and a per-connection cap (`HL_WS_MAX_USER_SUBS`, default 50) and shard reconnects.
  - The watcher caches orders under `bootstrap-orders|venue|wallet` (separate from the orders-tab key to avoid poisoning it with default-dex-only rows) and funding under `bootstrap|venue|wallet`; fills reuse `fills|venue|wallet`. This is the least-invasive split consistent with section 6's "per-call keys may reuse existing fills/orders".
  - Whether to expose `is_partial` when a non-hot first-pass history is <365d remains deferred per contract section 11.

## Risk-review fixes (impl, post-QA)

- B1 (blocker): `GetPeriodMetrics` now SELECTs/Scans `p.updated_at`, so `PeriodMetrics.UpdatedAt` is non-zero and `dbFallbackMetrics` gates on the row update time; integration roundtrip asserts it.
- H1: Performance ALL equity-only (nil metrics + usable live series) returns metrics=nil/ready and no DB fallback; degraded non-nil metrics and no-series cases still degrade/fallback.
- H2: `Budget` replaced the token bucket with an exact half-open 60s admission log for shared and reserve; starts empty, so any rolling 60s window admits <= configured budget. Burst/reserve/rolling-window tests added.
- H3: `OnDemandCache.GetOrFetch` uses a single-flight outcome struct (fromCache marker) instead of comparing arbitrary values; slice cache no longer panics. Concurrent slice + fresh/stale tests added.
- H4: watcher bootstrap now serializes cap-slot acquisition with teardown (torn-down flag + membership re-check before/after upstream Subscribe); a teardown during subscribe unsubscribes and releases the slot. Deterministic gated-dialer leak test added.
- H5: `UserStream.reconnect` re-reads `active` after backoff and filters before dial/register/send; unsubscribe-during-backoff test added with an injectable backoff wait.
- M1: REST bootstrap merges retained/WS-seeded fills into the watcher snapshot (and bootstrap emits use the merged snapshot) instead of replacing them.
- M2: ALL with a stale portfolio served via stale-on-error marks metrics `DataError` while keeping the portfolio `as_of`.
- M3: degraded live metrics with usable live equity/series prefer fresh DB metrics (metrics_source=synced) while keeping the live equity/series.
- M4: degraded live snapshots (`DataStatus=DataError`) are served but not cached (`GetOrFetchCacheable`); cache unit test added.
- M5: `FetchUserFills`, `FetchHistoricalOrders`, `FetchLedgerUpdates`, `FetchUserFunding` now use the single interactive 429 retry; table test added.
- M6: sync-warmed portfolio entries use `WithPortfolioCacheTTL` (wired from `HL_PORTFOLIO_CACHE_TTL`) instead of the cache-wide 60s; unit test asserts the published TTL.
- M7: acceptance tests added/updated: W4 burst + strict rolling window (`Budget`), W6 teardown leak (`TestWatcher_TeardownDuringSubscribe_NoLeak`), reconnect-unsubscribe (`TestUserStream_ReconnectSkipsUnsubscribedDuringBackoff`), slice-cache (`TestOnDemandCache_SliceSingleFlightAndStale`), plus M1/M3/M4/M6 coverage.
- Re-run (final): `go vet ./...` PASS; `go build ./...` PASS; `go test -short -count=1 ./internal/hyperliquid/... ./internal/trader/... ./internal/config/... ./internal/httpserver/...` PASS (hyperliquid 4.670s, trader 13.279s, config 0.314s, httpserver 0.702s/middleware 0.217s). Integration-tagged tests compile (`-run NoSuchTest_CompileOnly` PASS); execution remains DB-BLOCKED at localhost:5433; race remains BLOCKED (no cgo/gcc).

### QA checkpoint — hl-rate-budget

- Contract version: v1.0
- Conformance mock vs real BE: N/A — BE-only contract with no endpoint/DTO change (§2/§3); static swagger/no-wire check PASS. W1 zero-HL-call conformance test exists (`internal/trader/batch_conformance_integration_test.go:68`) but its execution is DB-BLOCKED (see Gates).
- Gates:
  - mirror hash: PASS — `plans/hl-rate-budget/contract.md` (canonical) and `FE_arbitrage/plans/hl-rate-budget/contract.md` (mirror) both SHA-256 `BA3ECBF4EBE9013C27B283AF3BE033AE83A215C94675F52AC95D6958DB10D6A0`.
  - m-commit-gate: PASS — `git diff --cached` empty (nothing staged, no opencode.json staged); `git log --oneline -3` = `c2e7501 perf(market-detail)...`, `3379678 feat(alias)...`, `8073fac feat(overview)...` (no feature commit/push by workers); impl checkpoint still has `Commit SHA: pending`. Worktree remains dirty with declared unrelated work (notificationpref/follow-groups, auth, traderfollow, migrations 000052/000053).
  - type-check: PASS — `go vet ./...` exit 0.
  - lint: NOT RUN — `golangci-lint` not installed in this environment.
  - format: PASS (feature files, scoped) — `gofmt -l` on every file from the impl checkpoint's "Files changed" list returned no files. (Repo-wide `gofmt -l` reports many pre-existing unformatted files; not attributable to this feature.)
  - unit: PASS — `go test -short -count=1 ./internal/hyperliquid/... ./internal/trader/... ./internal/config/... ./internal/httpserver/...` => `ok` hyperliquid 3.313s, trader 13.162s, config 0.289s, httpserver 0.737s, httpserver/middleware 0.193s. Targeted feature tests also re-run green (Budget/RetryAfter/429/PortfolioCache/DB fallback/buildLiveDetail/SWR/UserStream snapshot/Bootstrap cache/Lookback/Positions gate).
  - build: PASS — `go build ./...` exit 0.
  - e2e: NOT RUN — requires PostgreSQL/servers (DB blocked); contract expects no mock/fixture changes.
  - swagger/no-API-change (gate 6): PASS — `go test -short -count=1 -run Swagger ./internal/httpserver/...` => ok. Feature adds/removes/reshapes no endpoint or DTO: `internal/trader/handler.go` is unmodified and no feature file defines routes/DTO fields. `internal/httpserver/routes.go` diff only adds `notificationpref` routes; new swagger paths are `/v1/notification-preferences` and `/v1/trader-follows*` (pre-existing unrelated work), not this feature.
  - integration: BLOCKED — PostgreSQL `arbitrage_test` at localhost:5433 unreachable (connection refused; Docker not running). Tests compile/run but every DB test fails at `testPool`/ping in 0.00s; no product assertion was executed. Not a fake pass.
  - race: BLOCKED — `go test -short -race ...`: `go: -race requires cgo; enable cgo by setting CGO_ENABLED=1`; `CGO_ENABLED=0` and no `gcc` on PATH.
- Product: PASS (W1-W6)
  - W1 PASS — `sync=1` Detail (`internal/trader/service.go:388-433`) and Performance (`internal/trader/ondemand_service.go:866-867` -> `performanceSynced`) are DB-only; search unchanged; zero-call conformance test present (`internal/trader/batch_conformance_integration_test.go:68-127`); startup read-policy log present (`internal/app/app.go:418-424`).
  - W2 PASS — one `portfolio|venue|wallet` key (`internal/trader/portfolio_cache.go:59-61`) shared by detail/performance/series/ALL (`internal/trader/live_performance.go:280-293,345`); TTL/SWR/miss/error semantics implemented (`portfolio_cache.go:67-129`); bounded queue + single-flight refresh (`portfolio_cache.go:146-201`); scoped eviction with 2xTTL-first then oldest (`portfolio_cache.go:222-261`, invoked from universe `internal/trader/live_universe.go:67`).
  - W3 PASS — sync publisher warms the same key best-effort without overwriting fresher live data (`internal/trader/sync.go:489-491,537-547`); Detail fallback only for non-nil degraded metrics and preserves `data_status=error` (`internal/trader/service.go:371-386,436-493`); Performance fallback only when no usable live equity/series, otherwise keeps live curve + error status (`internal/trader/ondemand_service.go:897-978`, `live_performance.go:123-138`); ALL equity-only stays ready (`TestBuildLiveDetail_AllEquityOnlyReady`).
  - W4 PASS — weighted budget + interactive reserve (`internal/hyperliquid/budget.go:42-227`), shared instance wired into sync+live (`internal/app/app.go:279-297`), Retry-After parse (delta/HTTP-date) and global pause (`budget.go:154-168,229-250`; response hook `client.go:111-130`), interactive max 1 retry (`live.go:105-127`), enforce-off keeps legacy pacer/unpaced behavior (`client.go:87-104`, `app.go:282`), weights address=2 / non-address=1 (`tabs.go:63-80`, `clearinghouse.go:102,155`, `leaderboard.go:82,133`).
  - W5 PASS — tiered first-backfill lookback (`internal/trader/sync.go:272-279,825-832`), hot/cold portfolio cadence (`sync.go:427-435`), positions gate restored to `BackfillCompletedAt != nil` + hot (`sync.go:437,818-823`), config defaults/bounds in `internal/config/config.go:235-247,258-281`.
  - W6 PASS — `OnUserFillsSnapshot` forwarded by production sink (`internal/trader/hl_userstream_sink.go:25-30`; app wiring `internal/app/app.go:312-318,340`), real UserStream consumes frame and calls sink (`internal/hyperliquid/userstream.go:590-619,667-679`, test `internal/hyperliquid/userstream_snapshot_test.go`), watcher seeds/dedupes/caps 200 (`internal/trader/watcher.go:1089-1134`), cap enforced with priority exemption + REST fallback (`watcher.go:294-314,635-654`), bootstrap cache used (`watcher.go:756-863`).
- Env: BLOCKED (gates 4-5 only; gates 1-3, 6-8 executed and green)
- Failed tests:
  - Gate 4 integration: entire `./internal/trader/...` integration suite fails at DB ping (0.00s each) — `TestRepo_ListTrades_Keyset`, `TestHandler_BatchReadsIssueZeroHLCalls`, `TestRepo_LiveDBFallback`, `TestSync_WarmsPortfolioCache`, `TestRepo_DegradedLiveSnapshotFallback`, `TestSync_*`, `TestService_*`, `TestRepo_*`, `TestWS*`, `TestDiscovery_DiscoverAndRerun`, etc. Failure is environmental, not assertion.
  - Gate 5 race: build never starts (`-race requires cgo`).
- Raw logs:
  ```
  # gate 4 (representative; identical for every test)
  --- FAIL: TestHandler_BatchReadsIssueZeroHLCalls (0.00s)
      batch_conformance_integration_test.go:72: ping (is docker running?): failed to connect to `user=test database=arbitrage_test`:
          [::1]:5433 (localhost): dial error: dial tcp [::1]:5433: connectex: No connection could be made because the target machine actively refused it.
          127.0.0.1:5433 (localhost): dial error: dial tcp 127.0.0.1:5433: connectex: No connection could be made because the target machine actively refused it.
  FAIL github.com/qwerty7415963/go_be_arbitrage/internal/trader 13.443s
  # gate 5
  go: -race requires cgo; enable cgo by setting CGO_ENABLED=1
  # env
  go version go1.27.1 windows/amd64; CGO_ENABLED=0; gcc: not found
  Test-NetConnection localhost:5433 -> TcpTestSucceeded: False; docker: Docker Desktop engine pipe not found
  ```
- Risk review files:
  - concurrency: `internal/hyperliquid/budget.go`, `internal/hyperliquid/userstream.go`, `internal/trader/portfolio_cache.go`, `internal/trader/watcher.go`, `internal/trader/sync.go`
  - money: `internal/trader/live_performance.go` (read/aggregation only; no PnL/ROI/funding formula change), `internal/trader/service.go` (fallback mapping only)
  - migrations: none (feature adds no migration; 000052/000053 are unrelated)
  - auth: none
- Observations (non-blocking, no acceptance failure):
  - Sync-warmed portfolio entries inherit the cache-wide TTL (`internal/trader/sync.go:544` passes `0` -> `OnDemandCache.ttl` = 60s) rather than the configured `HL_PORTFOLIO_CACHE_TTL`; identical at the 60s default, but a non-default config would make sync-warmed entries fresh for 60s. All consumers still share `portfolio|venue|wallet`.
  - W6 still performs the cached REST fills bootstrap on first subscribe; the WS `userFills` snapshot seeds/limits the activity buffer (`watcher.go:1089`) but does not by itself skip the fills REST call. Reduced REST calls on repeated views come from the W2 bootstrap/fills caches.
  - `HL_BUDGET_REDIS_URL` is loaded but unused (contract §8 marks Redis as optional; in-process Budget is v1).
- Notes: no code edits and no commit/push performed by QA; FE repo untouched by this feature and contract mirror verified byte-identical. QA verdict: product PASS; env BLOCKED on DB + race only.

### QA checkpoint 2 — hl-rate-budget (re-run after risk-review fixes B1, H1-H5, M1-M7)

- Date: 2026-12-05
- Contract version: v1.0
- Scope: full gate re-run over the risk-review fix set; read-only on code, no commit/push. Coordinator instructed gate 4 integration execution be skipped (DB known down) and verified by compile only.
- Conformance mock vs real BE: N/A — BE-only contract with no endpoint/DTO change (§2/§3); swagger/no-wire check PASS. W1 zero-HL-call conformance test still present (`internal/trader/batch_conformance_integration_test.go:68`) and integration-compiles (execution DB-BLOCKED).
- Gates:
  - gate 1 type-check: PASS — `go vet ./...` exit 0.
  - gate 2 build: PASS — `go build ./...` exit 0.
  - gate 3 unit: PASS — `go test -short -count=1 ./internal/hyperliquid/... ./internal/trader/... ./internal/config/... ./internal/httpserver/...` => ok hyperliquid 5.359s, trader 13.317s, config 0.333s, httpserver 0.802s, httpserver/middleware 0.268s; exit 0.
  - gate 4 integration: BLOCKED (env) — PostgreSQL `arbitrage_test` at localhost:5433 unreachable (TCP 5433 refused; Docker Desktop engine pipe `//./pipe/dockerDesktopLinuxEngine` not found). Per coordinator, integration tests were not executed; compile verified: `go test -tags=integration -count=1 -run NoSuchTest_CompileOnly ./internal/trader/...` => ok `[no tests to run]` exit 0. Not a fake pass.
  - gate 5 race: BLOCKED (env) — `CGO_ENABLED=1 go test -short -race -count=1 ./internal/hyperliquid/... ./internal/trader/...` fails at build: `# runtime/cgo` / `cgo: C compiler "gcc" not found: exec: "gcc": executable file not found in %PATH%`; both packages `[build failed]`. No gcc on PATH.
  - gate 6 swagger/no-API-change: PASS — `go test -short -count=1 -run Swagger ./internal/httpserver/...` ok; `internal/trader/handler.go` unmodified; `internal/httpserver/routes.go` diff only adds the unrelated `notificationpref` import/registration; `docs/swagger.json` diff adds only `/v1/notification-preferences` and `/v1/trader-follows*` paths (pre-existing unrelated work) with 0 removed path lines. Feature adds/removes/reshapes no endpoint or DTO.
  - gate 7 mirror SHA-256: PASS — canonical `go_be_arbitrage/plans/hl-rate-budget/contract.md` and mirror `FE_arbitrage/plans/hl-rate-budget/contract.md` both `BA3ECBF4EBE9013C27B283AF3BE033AE83A215C94675F52AC95D6958DB10D6A0`.
  - gate 8 m-commit-gate: PASS — `git diff --cached` empty (0 staged files, no `opencode.json` staged); `git log --oneline -5` top = `c2e7501 perf(market-detail)`, `3379678 feat(alias)`, `8073fac feat(overview)`, `594c067 feat(search)`, `260d726 feat(notify)` — no feature commit; impl checkpoint line 6 still `Commit SHA: pending`. Worktree dirties are the declared feature files plus unrelated notificationpref/follow-groups/auth/traderfollow/dirty docs.
- Fix verification (targeted, executed `-short` unit unless noted):
  - B1 updated_at select/DB fallback: PASS (impl) / BLOCKED (execution) — `repository.go:257,265` now SELECTs/Scans `p.updated_at`; `repository_integration_test.go:264-265` asserts non-zero `UpdatedAt` ("B1"), integration-tagged so DB-BLOCKED; `detail_live_test.go` covers the fallback gating on row time.
  - H1 Performance ALL equity-only: PASS (unit detail) / BLOCKED (integration perf) — `TestBuildLiveDetail_AllEquityOnlyReady` PASS (nil metrics + live equity stays ready, no fallback); Performance-specific ALL equity-only case at `db_fallback_integration_test.go:256-269` (`TestRepo_DegradedLiveSnapshotFallback` part D) compiles, DB-BLOCKED.
  - H2 budget strict 60s burst + reserve: PASS — `budget.go` exact half-open 60s admission log for shared+reserve; `TestBudget_StrictRollingWindow`, `TestBudget_BurstAdmitsAtMostBudget`, `TestBudget_ReserveIsolation` all PASS.
  - H3 slice-safe GetOrFetch: PASS — `ondemand.go:144-194` single-flight `fetchOutcome{fromCache}` marker; `TestOnDemandCache_FreshSliceHit`, `TestOnDemandCache_SliceSingleFlightAndStale` PASS (no panic, stale retained).
  - H4 watcher subscribe/teardown leak: PASS — `watcher.go:130,307-354,664-674` tornDown flag + membership re-check around upstream Subscribe; `TestWatcher_TeardownDuringSubscribe_NoLeak` PASS (0 leaked subs, cap slot freed).
  - H5 reconnect re-read after backoff: PASS — `userstream.go:398,436-441` re-reads `active` after backoff via injectable `sleepFn`; `TestUserStream_ReconnectSkipsUnsubscribedDuringBackoff` PASS.
  - Detail degraded status: PASS — `TestBuildLiveDetail_DegradedNoDB`, `TestBuildLiveDetail_DegradedWithDBFallback` PASS (DataError preserved; no false ready).
  - Degraded snapshot not cached: PASS — `TestOnDemandCache_CacheableSkipsDegraded` PASS (degraded fetched twice, healthy cached once).
  - M1 fill merge: PASS — `TestWatcher_RestBootstrapMergesWSFills` PASS.
  - M2 stale portfolio -> DataError: BLOCKED (integration) — `TestLivePerformance_ALLStalePortfolioNotReady` (`db_fallback_integration_test.go:273-322`) compiles, DB-BLOCKED.
  - M3 degraded metrics prefer fresh DB while keeping live series: BLOCKED (integration) — covered in `TestRepo_DegradedLiveSnapshotFallback` (compiles); detail unit makes the analogous no-false-ready assertion.
  - M5 interactive 429 single retry: PASS — `TestLiveClient_429RetryOnce` PASS for userFills/historicalOrders/ledgerUpdates/userFunding.
  - M6 sync-warmed TTL: PASS — `TestPublishPortfolioCache_UsesConfiguredTTL` PASS (`sync.go:191,233-235,554` uses `WithPortfolioCacheTTL`).
  - M7 acceptance suite: PASS (unit present) / BLOCKED (integration present) — burst, teardown-leak, reconnect-unsubscribe, slice-cache unit tests present and green; B1/H1/M2/M3 acceptance in integration file compile only.
- Gaps: only execution gaps, no missing test artifacts. B1 roundtrip, H1 Performance ALL equity-only, M2, and M3 live-equity failure path are integration-tagged and were not executed (DB BLOCKED); they compile. Race/concurrency remains unverified by tooling (no cgo/gcc), reviewed manually only.
- Extra: `gofmt -l` on all 31 feature source/test files returned no files.
- Notes: no code edits and no commit/push by QA. QA verdict: product PASS; gate 4 + gate 5 BLOCKED on environment (DB, race toolchain) only.

## Risk re-review fixes (impl, R1-R6)

- R1 (medium): shared fills single-flight envelope interop. `getOrFetch` now accepts a foreign raw winner (no `fetchOutcome`) and serves it without re-setting; `watcher.bootstrapValue` unwraps a `fetchOutcome` won by `GetOrFetch`. Test `TestSingleflightEnvelopeInterop` races both directions on the shared `fills|venue|wallet` key and asserts `[]FillDTO` for both plus an unpoisoned cache.
- R2 (medium): per-wallet upstream refcount/generation. `WatcherManager.upstreamRefs` increments on slot acquisition and decrements on release/compensation; `upstream.Unsubscribe` only fires when the refcount reaches zero, so a stale-generation compensation cannot kill a replacement watcher's shared subscription. `removeWatcherLocked` reports the zero-ref signal. Test `TestWatcher_StaleCompensationKeepsReplacementSub` blocks the first Subscribe, installs a replacement watcher, and asserts the active sub/event flow survive and cap refcount returns to 0.
- R3 (medium): zero-shared budget fails fast. `Acquire` returns `ErrBudgetWeightExceedsCap` when the request can never fit the caller bucket (background > shared, or interactive > reserve+shared) instead of sleeping `budgetMaxWait`. Test `TestBudget_ZeroSharedFailsFast` covers reserve==total and oversized interactive.
- R4 (low): `SyncService.WithCacheMaxWallets` (wired from `HL_CACHE_MAX_WALLETS`) now drives sync portfolio eviction instead of the package default. Test `TestPublishPortfolioCache_UsesConfiguredMaxWallets`.
- R5 (low): interactive 429 retry wait is bounded by the per-request timeout (`doWithRetryWithin`: single vs window timeouts) and caller ctx. Test `TestLiveClient_429RetryWaitBoundedByTimeout` (Retry-After 60s, request timeout 500ms, completes < 2s).
- R6 (low): shared `liveMetricsUsable` semantics used by Performance; ALL equity-only (nil metrics + usable equity/series) is ready in both Detail and Performance, while degraded/non-usable snapshots still fall back/mark error. Test `TestLiveMetricsUsable` plus existing `TestBuildLiveDetail_AllEquityOnlyReady` and integration case D.
- Re-run (final): `go vet ./...` PASS; `go build ./...` PASS; `go test -short -count=1 ./internal/hyperliquid/... ./internal/trader/... ./internal/config/... ./internal/httpserver/...` PASS (hyperliquid 5.822s, trader 13.306s, config 0.274s, httpserver 0.787s, middleware 0.248s). Integration-tagged tests compile (`-run NoSuchTest_CompileOnly` PASS); execution remains DB-BLOCKED at localhost:5433; race remains BLOCKED (no cgo/gcc).
- Evidence: final feature-path `git diff --stat` = `26 files changed, 1844 insertions(+), 197 deletions(-)`, plus new untracked files (`budget.go`, `portfolio_cache.go`, `ondemand_cache_test.go`, `watcher_teardown_test.go`, `live_retry_test.go`, etc.). No commit/push; unrelated dirty files untouched.

### QA checkpoint 3 (final) — hl-rate-budget (re-run after R1-R6)

- Date: 2026-12-05
- Contract version: v1.0
- Scope: final QA gate re-run for v1.0 after the R1-R6 risk re-review fixes. Read-only on code (no edits, no `swag`, no commit/push); only this checkpoint was appended.
- Verdict: PASS — gates 1-3, 6-8 green; gates 4 and 5 BLOCKED by environment only (DB at localhost:5433 down; no gcc/cgo). All R1-R6 tests exist and pass under `-short`.
- Conformance mock vs real BE: N/A — BE-only contract with no endpoint/DTO change (§2/§3). Swagger/no-wire check PASS (gate 6).

Gate results:
1. type-check: PASS — `go vet ./...` exit 0.
2. build: PASS — `go build ./...` exit 0.
3. unit: PASS — `go test -short -count=1 ./internal/hyperliquid/... ./internal/trader/... ./internal/config/... ./internal/httpserver/...` => `ok` hyperliquid 5.700s, trader 13.284s, config 0.324s, httpserver 0.733s, httpserver/middleware 0.215s; exit 0.
4. integration: BLOCKED (env) — DB unreachable; tests compile. Compile check `go test -tags=integration -count=1 -run NoSuchTest_CompileOnly ./internal/trader/...` => `ok ... [no tests to run]` exit 0. Actual run `go test -tags=integration -count=1 -run TestHandler_BatchReadsIssueZeroHLCalls ./internal/trader/...` fails at DB ping only:
   ```
   --- FAIL: TestHandler_BatchReadsIssueZeroHLCalls (0.03s)
       batch_conformance_integration_test.go:72: ping (is docker running?): failed to connect to `user=test database=arbitrage_test`:
           [::1]:5433 (localhost): dial error: dial tcp [::1]:5433: connectex: No connection could be made because the target machine actively refused it.
           127.0.0.1:5433 (localhost): dial error: dial tcp 127.0.0.1:5433: connectex: No connection could be made because the target machine actively refused it.
   FAIL github.com/qwerty7415963/go_be_arbitrage/internal/trader 0.377s
   ```
   Environment: `Test-NetConnection localhost:5433` TcpTestSucceeded=False; Docker service `com.docker.service` Stopped. Not a fake pass.
5. race: BLOCKED (env) — `CGO_ENABLED=1 go test -short -race -count=1 ./internal/hyperliquid/... ./internal/trader/...` fails at build:
   ```
   # runtime/cgo
   cgo: C compiler "gcc" not found: exec: "gcc": executable file not found in %PATH%
   FAIL github.com/qwerty7415963/go_be_arbitrage/internal/hyperliquid [build failed]
   FAIL github.com/qwerty7415963/go_be_arbitrage/internal/trader [build failed]
   ```
   `gcc` not on PATH; no C toolchain in this Windows environment. Not a fake pass.
6. swagger/no-API-change: PASS — `go test -short -count=1 -run Swagger ./internal/httpserver/...` => ok (httpserver 0.386s; middleware `[no tests to run]`). `internal/trader/handler.go` unmodified (`git status --porcelain` empty). `docs/swagger.json` diff removes 0 path lines (`^-\s*"/v1` none) and adds only unrelated `/v1/notification-preferences` and `/v1/trader-follows*` paths; the few removed lines are inside unrelated telegram/follow-group definitions. Feature adds/removes/reshapes no endpoint or DTO.
7. mirror SHA-256: PASS — canonical `go_be_arbitrage/plans/hl-rate-budget/contract.md` and mirror `FE_arbitrage/plans/hl-rate-budget/contract.md` both `BA3ECBF4EBE9013C27B283AF3BE033AE83A215C94675F52AC95D6958DB10D6A0`.
8. m-commit gate: PASS — 0 staged files (`git diff --cached --name-only` empty, no `opencode.json` staged); `git log --oneline -5` top = `c2e7501 perf(market-detail)`, `3379678 feat(alias)`, `8073fac feat(overview)`, `594c067 feat(search)`, `260d726 feat(notify)` — no feature commit; impl checkpoint still `Commit SHA: pending`.

R1-R6 test existence + result (each `-short -count=1`, all PASS):
- R1 fills single-flight interop (`GetOrFetch` + `bootstrapValue`): `TestSingleflightEnvelopeInterop` (get-or-fetch wins + bootstrap wins subtests) — PASS. Impl: `internal/trader/ondemand.go:144-196` (`fetchOutcome` + foreign-winner branch); unwrap at `internal/trader/watcher.go:933`.
- R2 per-wallet upstream refcount/blocking subscribe: `TestWatcher_StaleCompensationKeepsReplacementSub` — PASS. Impl: `internal/trader/watcher.go:182-185,215,328-346` (`upstreamRefs`).
- R3 `ErrBudgetWeightExceedsCap` fail-fast: `TestBudget_ZeroSharedFailsFast` — PASS. Impl: `internal/hyperliquid/budget.go:14-16,128,131`.
- R4 configurable sync cache bound (`HL_CACHE_MAX_WALLETS`): `TestPublishPortfolioCache_UsesConfiguredMaxWallets` — PASS. Impl: `internal/trader/sync.go:192,242-246,566-568` (`WithCacheMaxWallets`).
- R5 bounded interactive retry wait: `TestLiveClient_429RetryWaitBoundedByTimeout` — PASS (0.51s). Impl: `internal/hyperliquid/live.go:111,118` (`doWithRetryWithin`).
- R6 ALL-equity-only readiness (Detail + Performance): `TestBuildLiveDetail_AllEquityOnlyReady` + `TestLiveMetricsUsable` — PASS. Impl: `internal/trader/live_performance.go:123-126` (`liveMetricsUsable`).
- Also green from gate 3: `gofmt -l` on feature source/test files returned no files.

Blockers: none on product/QA; only environment blocks gates 4 (PostgreSQL `arbitrage_test` @ localhost:5433 connection refused, Docker stopped) and 5 (no gcc/cgo for `-race`). Integration-tagged tests compile. No code edits, no commit/push by QA; FE untouched except byte-identical contract mirror verification.

## Final risk review fixes (R2, R6)

- R2 (HIGH, fixed with preferred approach): `hyperliquid.UserStream` now keeps a per-address `refs` map. Duplicate Subscribe only increments refs (no extra frames/connection); Unsubscribe decrements and only at refs 0 clears `active[addr]`, writes the wire unsubscribe and closes an idle connection. Reconnect behavior is unchanged: `active` stays true while refs remain, and final unsubscribe during backoff is still filtered. The WatcherManager per-wallet `upstreamRefs` remains as the first line of defense (unsubscribe only at manager refcount 0), so a delayed stale teardown cannot starve a replacement watcher. Tests: `TestUserStream_RefcountedSubscribeUnsubscribe` (duplicate sub/unsub wire behavior), `TestWatcher_StaleTeardownKeepsUserStreamSub` (real UserStream + replacement watcher, stale delayed Unsubscribe, active sub survives, events flow, cap/refcount balanced), plus the existing blocking-subscribe leak tests.
- R6 (LOW, fixed): `buildLiveDetail` now treats nil metrics with no usable equity/series as degraded: it tries DB fallback and otherwise returns `DataStatus=DataError`; nil metrics with usable equity/series (ALL equity-only success) stays `DataReady`, matching Performance's `liveMetricsUsable`. Test: `TestBuildLiveDetail_NilMetricsNoSeriesError` plus existing `TestBuildLiveDetail_AllEquityOnlyReady`.
- Re-run (final): `go vet ./...` PASS; `go build ./...` PASS; `go test -short -count=1 ./internal/hyperliquid/... ./internal/trader/... ./internal/config/... ./internal/httpserver/...` PASS (hyperliquid 6.107s, trader 13.595s, config 0.327s, httpserver 0.729s, middleware 0.187s). Integration-tagged tests compile (`-run NoSuchTest_CompileOnly` PASS); execution remains DB-BLOCKED at localhost:5433; race remains BLOCKED (no cgo/gcc).
- Evidence: changes in `internal/hyperliquid/userstream.go` / `userstream_test.go`, `internal/trader/watcher.go` / `watcher_teardown_test.go`, `internal/trader/service.go` / `detail_live_test.go`; feature-path `git diff --stat` = `26 files changed, 1931 insertions(+), 198 deletions(-)` plus untracked feature files. No commit/push; unrelated dirty files untouched.

## Latent fix: Reconnect upstream refcount

- Finding: `WatcherManager.Reconnect` called `upstream.Subscribe` directly without taking a manager upstream ref. With `UserStream` per-address refcounts this added a non-owning ref, so final teardown left `active[addr]` set and leaked one ref (dormant; no production caller yet).
- Fix: Reconnect no longer re-subscribes upstream. The bootstrap path (and UserStream's own transport reconnect logic) owns the subscription; Reconnect only drives RECONNECT -> RESYNC -> RECONCILE -> LIVE and the gated REST resync. This keeps manager `upstreamRefs` and UserStream `refs` balanced with no extra wire frames.
- Test: `TestWatcher_ReconnectKeepsUpstreamRefcount` uses a real `hyperliquid.UserStream` + fake transport: initial Subscribe writes 2 frames, Reconnect adds no frames and keeps one active address, final teardown drops `active[addr]` to 0 and both manager `userSubs`/`upstreamRefs` to 0.
- Re-run (final): `go vet ./...` PASS; `go build ./...` PASS; `go test -short -count=1 ./internal/hyperliquid/... ./internal/trader/... ./internal/config/... ./internal/httpserver/...` PASS (hyperliquid 6.185s, trader 13.925s, config 0.313s, httpserver 0.780s, middleware 0.191s). Integration-tagged tests compile (`-run NoSuchTest_CompileOnly` PASS); execution remains DB-BLOCKED at localhost:5433; race remains BLOCKED (no cgo/gcc).
- Evidence: `internal/trader/watcher.go`, `internal/trader/watcher_teardown_test.go`, `internal/trader/userstream_sink_test.go` (fake transport now records writes); feature-path `git diff --stat` = `26 files changed, 1931 insertions(+), 201 deletions(-)` plus untracked feature files. No commit/push; unrelated dirty files untouched.

## Re-verification 2026-12-06 (after qa-blockers + sync-projector-locking)

- `go vet ./...` PASS; `go build ./...` PASS.
- `go test -short -count=1 ./internal/hyperliquid/...` PASS; `go test -short -count=1 ./internal/trader/ -run 'Budget|Portfolio|Cache|Fallback|Lookback|Snapshot|SWR|Conformance'` PASS.
- Implementation confirmed complete (W1–W6); no code changes in this pass.
- Integration/e2e remain DB-gated: specs present (`batch_conformance_integration_test.go`, `db_fallback_integration_test.go`, `userstream_snapshot_test.go`); not executed here to avoid churning the shared dev DB at localhost:5433. Run via `make test-integration`/CI on an isolated DB.

## Integration gate + §11 resolution 2026-12-06

### Integration gate on isolated DB (PASS)
Ran on a fresh `postgres:16-alpine` instance `arbitrage-postgres-itest` at `:5434` (migrated with `migrate up`; live `:5433` untouched). Env: `ARBITRAGE_DB_HOST=localhost ARBITRAGE_DB_PORT=5434 ARBITRAGE_DB_USER=test ARBITRAGE_DB_PASSWORD=test ARBITRAGE_DB_NAME=arbitrage_test`.
- `go test -tags=integration -count=1 ./internal/trader/` for the rate-budget specs:
  - `TestHandler_BatchReadsIssueZeroHLCalls` (W1) PASS
  - `TestRepo_LiveDBFallback` (W3) PASS
  - `TestSync_WarmsPortfolioCache` (W3) PASS
  - `TestRepo_DegradedLiveSnapshotFallback` (W3/M-series) PASS
  - `TestLivePerformance_ALLStalePortfolioNotReady` (M2) PASS
- Fix applied to make the gate green: two assertions compared a nanosecond `time.Now()` to Postgres' microsecond-precision readback (`!.Equal(asOf)`). `asOf` is now `.Truncate(time.Microsecond)` at the seed site (`internal/trader/db_fallback_integration_test.go`). Test-only; product behavior unchanged (`as_of` is still the DB vintage).

### §11 open questions — resolved (contract v1.1)
- **WS cap (3a)**: Hyperliquid docs (corroborated by multiple clients) cap per IP at 10 WS connections, 1000 subscriptions, and **10 unique users across user-specific WS subscriptions** (mainnet observed 15). Our `HL_WS_MAX_USER_SUBS` default of 50 exceeded the documented 10-user cap. Changed default **50→10** (`internal/config/config.go`), test updated (`config_test.go`), contract §4 updated. Wallets beyond the cap use REST bootstrap (W6 fallback). Per-connection `MaxSubsPerConn=30` constant left as a conservative total-sub cap.
- **Retry-After (3b)**: confirmed implemented — `ParseRetryAfter` handles delta-seconds and HTTP-date, invalid/absent → 0 (pacer backoff); covered by `TestParseRetryAfter` + `TestClient_429RetryAfterPausesBudget`.
- **Per-address info limit (3)**: not published by HL; address-based limits apply to trading actions, not `/info` reads — no action.
- **is_partial for ALL <365d (3c)**: DEFERRED (confirmed for v1). `is_partial` continues to mean "fetch incomplete/truncated"; tiered first-pass depth is surfaced via lookback config, not by overloading `is_partial`. No semantic change.

### Files changed (this pass)
- `internal/config/config.go` (WS cap default 10), `internal/config/config_test.go`, `internal/trader/db_fallback_integration_test.go` (precision), `plans/hl-rate-budget/contract.md` (v1.1), this checkpoint.
