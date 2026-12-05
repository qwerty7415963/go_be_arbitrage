# Market Detail Performance — Contract v1.0

> **Status:** Draft — pending approval
> **Date:** 2026-12-03
> **Canonical:** `go_be_arbitrage/plans/market-detail-performance/contract.md`
> **Mirror:** `FE_arbitrage/plans/market-detail-performance/contract.md` (byte-identical)
> **Change control:** any change requires human approval + version bump + mirror sync. Workers are read-only on this file.

## 1. Scope & precedence

Hard rules > `AGENTS.md` > this contract > task instructions.

### 1.1 Goal

Make the market detail page (`/traders/markets/{market}`) fast and stable regardless of raw trade volume:

- Eliminate the live `GROUP BY` over `trader_trades` in `MarketWallets` by reading a pre-aggregated daily rollup scoped by `(venue, market, wallet, day)`.
- Make the server cache actually hit by keying it on date-normalized ranges instead of millisecond timestamps.
- Remove full scans in `MarketDetail` (snapshot/coverage) via a `trader_positions` index.

### 1.2 In scope

- New table `trader_market_daily_stats` + backfill + indexes (migration `000051`).
- Incremental maintenance inside `Repository.ReplaceTradesForDay` (same transaction).
- Rewrite `Repository.GetMarketWallets` + `Service.MarketWallets` to read the rollup, single-pass count, and enrich only the requested page.
- Normalize the `marketWalletsCache` key to UTC dates; normalize FE `from`/`to` so URLs/cache keys are stable.
- Add `trader_positions (venue_id, coin)` index; consolidate `GetMarketSnapshot` round trips where safe.
- Retention pruning for the new table; cascade on dead-trader prune.
- Tests (unit/handler/integration/e2e), `docs/TESTPLAN.md`, FE `docs/test-cases.md`, swagger regenerated.

### 1.3 Out of scope

- No change to the market wallets **response shape** or FE table columns/behavior (aside from timestamp normalization).
- No change to trade ingestion logic beyond the same-transaction rollup maintenance.
- No change to `MarketDetail` response fields or date semantics (snapshot/coverage remain range-independent).
- No change to other trader endpoints (`/traders`, overview, bucket detail).
- No materialized views; no new background job process (rollup is updated in the existing write path).
- No change to `trader_daily_stats` (wallet/global) semantics.

### 1.4 Decisions

| ID | Decision |
|----|----------|
| D1 | The rollup grain is `(venue_id, market, wallet_address, stat_date)` where `stat_date` is the UTC calendar day of `trader_trades.closed_at`. |
| D2 | Market wallet filtering uses **UTC day granularity**: `from`/`to` are normalized to UTC dates and the query uses `stat_date BETWEEN fromDate AND toDate` inclusive. Boundary days are included in full. |
| D3 | `last_trade_after` is still exact: it compares against `MAX(closed_at)` (sub-second) reconstructed from the rollup, not the date. |
| D4 | Win rate = `SUM(win_count)/SUM(trade_count)`; wins are trades with `pnl > 0` (matches current SQL). |
| D5 | Rollup is maintained in the **same transaction** as `ReplaceTradesForDay` (delete+recompute the wallet's day), so it is crash-safe and consistent with `trader_trades`. |
| D6 | No dual-read/fallback to raw trades in production paths. Backfill makes the rollup authoritative at cutover. |
| D7 | The market wallets cache key uses `(venue, market, fromDate, toDate, filters, sort, dir, page, limit)`; millisecond/time-of-day never affects the key. |
| D8 | `trader_market_daily_stats` cascades on `trader_registry` delete and is pruned by retention on the same schedule basis as `trader_daily_stats`. |
| D9 | `MarketWallets` must perform at most: 1 rollup query (page + total) + 1 enrichment query for the page rows. No N+1. |

## 2. API contract

### 2.1 `GET /v1/traders/markets/{market}/wallets`

Request query params unchanged: `venue`, `from`, `to`, `win_rate_min`, `trades_min`, `last_trade_after`, `groups`, `sort`, `dir`, `page`, `limit`.

Response shape unchanged (`MarketWalletRow[]` + `meta`). Only semantics change:

- `from`/`to` are interpreted at UTC-day granularity (D2). The server normalizes both to dates before query/cache.
- All aggregate fields remain exact across the included days.
- `meta.total` / `total_pages` unchanged.
- Sorting keys unchanged: `volume`, `pnl`, `trades`, `win_rate`, `last_trade`, `open_notional`, `open_upnl`, `leverage`.

### 2.2 `GET /v1/traders/markets/{market}`

Response unchanged. `MarketDetail` reads header + snapshot + coverage; no date semantics. Performance work is query/index-only.

### 2.3 Error behavior

- Unknown venue / empty market: unchanged (`INVALID_FILTER`).
- Invalid `sort`/`dir`, `win_rate_min` out of `0..100`, `trades_min < 0`: unchanged validation and messages.
- `page < 1` and `limit < 1 || > 100`: unchanged clamping (`page=1`, `limit=20`).

## 3. Data model & migration

### 3.1 Migration `000051_market_daily_stats`

Up:

```sql
CREATE TABLE IF NOT EXISTS trader_market_daily_stats (
  venue_id       UUID NOT NULL,
  market         TEXT NOT NULL,
  wallet_address TEXT NOT NULL CHECK (wallet_address = lower(wallet_address)),
  stat_date      DATE NOT NULL,
  trade_count    BIGINT NOT NULL DEFAULT 0,
  win_count      BIGINT NOT NULL DEFAULT 0,
  realized_pnl   NUMERIC(30,12) NOT NULL DEFAULT 0,
  volume         NUMERIC(30,12) NOT NULL DEFAULT 0,
  long_count     BIGINT NOT NULL DEFAULT 0,
  short_count    BIGINT NOT NULL DEFAULT 0,
  last_trade_at  TIMESTAMPTZ NULL,
  updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (venue_id, market, wallet_address, stat_date),
  FOREIGN KEY (venue_id, wallet_address)
    REFERENCES trader_registry (venue_id, wallet_address) ON DELETE CASCADE
);

-- Range scan for market wallets (index-only: all aggregated columns included).
CREATE INDEX IF NOT EXISTS idx_market_daily_market_date
  ON trader_market_daily_stats (venue_id, market, stat_date)
  INCLUDE (wallet_address, trade_count, win_count, realized_pnl, volume, long_count, short_count, last_trade_at);

-- Retention cleanup by date.
CREATE INDEX IF NOT EXISTS idx_market_daily_date
  ON trader_market_daily_stats (stat_date);

-- Snapshot/coverage full-scan removal.
CREATE INDEX IF NOT EXISTS idx_trader_positions_venue_coin
  ON trader_positions (venue_id, coin)
  INCLUDE (side, position_value, unrealized_pnl, margin_used, leverage, updated_at);

-- Backfill from existing durable trades (UTC day).
INSERT INTO trader_market_daily_stats
  (venue_id, market, wallet_address, stat_date, trade_count, win_count,
   realized_pnl, volume, long_count, short_count, last_trade_at, updated_at)
SELECT t.venue_id, t.market, t.wallet_address,
       (t.closed_at AT TIME ZONE 'UTC')::date AS stat_date,
       COUNT(*)::bigint,
       COUNT(*) FILTER (WHERE t.pnl > 0)::bigint,
       COALESCE(SUM(t.pnl), 0),
       COALESCE(SUM(t.volume), 0),
       COUNT(*) FILTER (WHERE t.side = 'LONG')::bigint,
       COUNT(*) FILTER (WHERE t.side = 'SHORT')::bigint,
       MAX(t.closed_at),
       NOW()
FROM trader_trades t
GROUP BY t.venue_id, t.market, t.wallet_address, (t.closed_at AT TIME ZONE 'UTC')::date
ON CONFLICT (venue_id, market, wallet_address, stat_date) DO UPDATE SET
  trade_count   = EXCLUDED.trade_count,
  win_count     = EXCLUDED.win_count,
  realized_pnl  = EXCLUDED.realized_pnl,
  volume        = EXCLUDED.volume,
  long_count    = EXCLUDED.long_count,
  short_count   = EXCLUDED.short_count,
  last_trade_at = EXCLUDED.last_trade_at,
  updated_at    = NOW();
```

Down (rollup data is derived and disposable):

```sql
DROP INDEX IF EXISTS idx_trader_positions_venue_coin;
DROP INDEX IF EXISTS idx_market_daily_date;
DROP INDEX IF EXISTS idx_market_daily_market_date;
DROP TABLE IF EXISTS trader_market_daily_stats;
```

Notes:
- `stat_date` is always the UTC day (D1). Use `(closed_at AT TIME ZONE 'UTC')::date` for determinism (server TZ-independent).
- The backfill is idempotent (`ON CONFLICT` upsert).
- FK cascade (D8) removes rollup rows when a dead trader is pruned from `trader_registry`.

### 3.2 Write-path maintenance

`Repository.ReplaceTradesForDay` (`internal/trader/repository.go:554`) is the single writer of `trader_trades`. Inside its existing transaction, after delete+insert for `(venue, wallet, day)`:

1. `DELETE FROM trader_market_daily_stats WHERE venue_id=$1 AND wallet_address=$2 AND stat_date=$3::date;`
2. `INSERT ... SELECT` recomputing that wallet's day from `trader_trades` (grouped by `market`), same expressions as the backfill.
3. Commit together with the trade replace.

This preserves crash-safety: either both the trades and the rollup for that day are replaced, or neither.

### 3.3 Retention

- Add `CleanupTraderMarketDaily` (or extend `CleanupTraderDaily`) deleting `trader_market_daily_stats WHERE stat_date < CURRENT_DATE - $1::interval`.
- Wire it into `RetentionResult`/run with the same max-age basis used for `trader_daily_stats`.
- Dead-trader pruning relies on FK cascade (no extra delete).

## 4. Query changes

### 4.1 `Repository.GetMarketWallets` (rewrite)

Source: `trader_market_daily_stats` instead of `trader_trades`.

1. Normalize `from`/`to` to UTC dates; `stat_date BETWEEN fromDate AND toDate`.
2. Aggregate by wallet: `SUM(trade_count)`, `SUM(win_count)`, `SUM(realized_pnl)`, `SUM(volume)`, `SUM(long_count)`, `SUM(short_count)`, `MAX(last_trade_at)`.
3. Apply filters: `win_rate_min` (computed from summed counts), `trades_min`, `last_trade_after` (against `MAX(last_trade_at)`), `groups` (`EXISTS` on `trader_group_members`, unchanged).
4. Join `trader_registry` for `display_name`.
5. Sort + paginate (LIMIT/OFFSET). Compute `total` in the same statement via `COUNT(*) OVER()` over the filtered set (before LIMIT).
6. Enrich only page rows: `LEFT JOIN trader_positions` (open position fields) and latest `end_equity` (via indexed `trader_equity_daily` lookup / `LEFT JOIN LATERAL`), scoped to the page addresses.

`bias` from long/short counts and `cohort` from `end_equity` keep the same derivation as today.

### 4.2 `Service.MarketWallets`

- Cache key (D7): `mw|<venue>|<market>|<fromDate>|<toDate>|<win>|<trades>|<last>|<groups>|<sort>|<dir>|<page>|<limit>`.
- TTL stays 5 minutes. Cache stores page rows + total.
- Keep validation/clamping as today.

### 4.3 `MarketDetail` / snapshot

- `GetMarketSnapshot`: with `idx_trader_positions_venue_coin`, the side aggregate, `COUNT(DISTINCT wallet_address)` coverage, and `MAX(updated_at)` no longer full-scan. Optionally merge the `open_interest` and `MAX(updated_at)` lookups into fewer round trips; if merged, keep identical output.
- `MarketDetail` cache (30s) is unchanged; no `from`/`to` in its key.

## 5. FE behavior

### 5.1 Timestamp normalization

- Normalize `from`/`to` before use and before writing to the URL:
  - `from` = UTC start-of-day of the selected start date.
  - `to` = UTC end-of-day of the selected end date (`23:59:59.999Z`), or the next-day start minus 1ms.
- Apply in both the default range (`page.tsx`) and `MarketWalletTable`'s date picker/reset handlers.
- No visual change expected: the picker already shows dates.

### 5.2 No type/response changes

- `MarketWalletRow` FE type and table stay unchanged (server response shape is stable).
- Hooks (`useMarketWallets`) query keys intentionally keep `from`/`to`; after normalization they are stable across reloads.

## 6. Edge cases & errors

- Empty rollup for the range: `data = []`, `total = 0`, `total_pages = 1` (unchanged).
- Wallet in `trader_registry` but no trades in range: not returned (same as today).
- Boundary days: fully included (D2). Documented behavior change from exact-timestamp filtering.
- `last_trade_after` filtering remains exact to the second via `last_trade_at`.
- Backfill while writes are happening: `ON CONFLICT` upsert; the write-path recompute keeps the current day consistent.
- Wallets pruned by retention: rollup rows cascade; no orphans.
- `from > to`: picker already rejects; server clamps range to empty result if received.
- Large date span (up to 365d): daily rows per market-wallet are bounded by days, still far smaller than raw trades.

## 7. Testing requirements

### BE
- Unit/handler: `MarketWallets` filters/sort/pagination/serialization unchanged; cache key normalizes millis; validation errors unchanged.
- Integration:
  - Rollup maintenance: `ReplaceTradesForDay` delete+insert updates `trader_market_daily_stats` for the wallet/day (and removes stale markets of that day).
  - `GetMarketWallets` results match a raw-trade reference aggregation over the same date range (within day-granularity semantics).
  - Migration up backfills correctly; down drops table/indexes.
  - `last_trade_after` exact filtering from rollup.
  - Snapshot/coverage results unchanged with the new `trader_positions` index.
- E2E: `TestE2E_BucketDetail`-style flow for market detail: wallets page returns expected rows/meta; date range change returns consistent data.
- `docs/TESTPLAN.md` updated; `swag init` (only if swagger content changes; expected none).

### FE
- Unit: default range and picker normalize to UTC day boundaries; URL params stable.
- E2E: market detail page loads wallet table; changing date range updates rows.
- `docs/test-cases.md` updated.

### Perf verification
- `EXPLAIN (ANALYZE, BUFFERS)` on the new `GetMarketWallets` query shows index scan on `idx_market_daily_market_date` and no seq scan on `trader_trades`.
- `MarketDetail` snapshot/coverage plans use `idx_trader_positions_venue_coin`.
- Capture before/after timings on a representative market (e.g. BTC, 7d) in the completion report.

## 8. Acceptance criteria

- `trader_market_daily_stats` exists, is backfilled, and is maintained by `ReplaceTradesForDay` in the same transaction.
- `MarketWallets` no longer scans/aggregates `trader_trades`; it reads the rollup and enriches only the page.
- Two consecutive identical requests (differing only in millisecond timestamps) hit the same cache entry.
- `MarketWallets` numeric results match the previous implementation over the same UTC date range (D2 boundary semantics aside), verified by integration test.
- `MarketDetail` snapshot/coverage no longer full-scan `trader_positions`.
- Retention prunes the rollup; dead-trader prune cascades.
- `go vet`, targeted/full tests per tier, `pnpm type-check`, relevant E2E pass.

## 9. Rollout & rollback

- Non-destructive up migration (creates a derived table + index; backfill is additive).
- Deploy order: run migration (table + backfill + indexes) → deploy BE (rollup maintenance + new read path) → deploy FE (timestamp normalization).
- Rollback: revert BE/FE; drop the derived table + indexes via the down migration. `trader_trades` remains the source of truth, so no data loss.
- If the rollup is ever suspected stale, rebuild by re-running the backfill `INSERT ... SELECT` (idempotent).

## 10. Work breakdown (dispatch later)

1. BE migration `000051` (table, indexes, backfill, down) + retention cleanup wiring.
2. BE write path: rollup maintenance in `ReplaceTradesForDay`.
3. BE read path: rewrite `GetMarketWallets`, cache key, enrich-page; `MarketDetail` index/query consolidation.
4. BE tests: unit/handler/integration/e2e + TESTPLAN + perf notes.
5. FE: timestamp normalization in `page.tsx` + `market-wallet-table.tsx`; unit/e2e; test-cases update.
6. QA/perf verification and report.

## 11. Risks

- **Correctness drift** between rollup and raw trades if a new write path to `trader_trades` is added later. Mitigation: keep `ReplaceTradesForDay` the only writer (enforced by review) and add an integration parity test.
- **Migration backfill time** on large `trader_trades` tables. Mitigation: single aggregate pass; run during low traffic; it is idempotent.
- **Day-granularity semantics change** at range boundaries (D2). Mitigation: documented, picker is date-based, e2e covers behavior.
- **Cache staleness** up to 5 minutes for new trades; unchanged from today's intent.
