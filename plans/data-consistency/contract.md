# Data Consistency & Total Account Value — Contract v1.0

> **Status:** Approved — v1.0
> **Date:** 2026-12-08
> **Canonical:** `go_be_arbitrage/plans/data-consistency/contract.md`
> **Mirror:** `FE_arbitrage/plans/data-consistency/contract.md` (byte-identical)

## 1. Goal

One definition of account value and one canonical source for period metrics across
Wallet Detail, Scanner, Follows, Groups and Overview.

## 2. Decisions

| ID | Decision |
|----|----------|
| D1 | `perp_account_value` = Hyperliquid `clearinghouseState.marginSummary.accountValue`. |
| D2 | `spot_total_usd` = Σ spot balance × mid (USDC = 1); `spot_available_usd = spot_total_usd − hold`. Token without a mid → `value_usd = null` (raw amount still shown). |
| D3 | `total_account_value = perp_account_value + spot_available_usd`; cross-check HL portfolio `allTime` last; expose `as_of`. |
| D4 | Period metrics (ROI/PnL/volume/trades/win rate/PF/max DD) are canonical from the **synced DB** (`trader_period_metrics`, `trader_daily_stats`, `trader_equity_*`) on every surface. Live endpoints are for current state only (account/positions/balances/activity). |
| D5 | Hot-wallet sync cadence (fills + period metrics + portfolio/equity) = **30m** (`trader_sync_hot_interval_seconds` admin setting; no env); cold remains 72h. |
| D6 | Perps vs combined equity are stored separately: `trader_equity_daily` perp columns + `trader_equity_intraday.account_value_perp`. Group/follows/overview are **perps-only** and labelled “Perp account value”. |
| D7 | Until perp equity is backfilled, perps charts may fall back to combined with an explicit label; the 30m sync fills perp data. |
| D8 | `LiveCacheTTL` stays 60s; current-state freshness is bounded by that cache + WS. |
| D9 | `metrics_source` (`live`/`synced`), `as_of` and `is_partial` are surfaced in the UI. |

## 3. API changes

- `GET /v1/traders/{wallet}/balances`:
  - `SpotBalanceDTO.value_usd` (nullable), `SpotBalancesDTO.total_usd`, `available_usd`.
  - `BalancesDTO.total_account_value` (D3).
- `GET /v1/traders/{wallet}/performance?sync=1`:
  - `perps` uses perp equity columns; `combined` uses base columns.
  - 24H series from `trader_equity_intraday` (perp/combined).
- `GET /v1/traders/{wallet}?sync=1` remains the canonical metrics read model.
- Group/follows/overview continue to use DB period metrics and perp equity; labels perps.

## 4. Data & migration

`000056_equity_perp_split` (additive):
- `trader_equity_daily`: `start_equity_perp`, `end_equity_perp`, `peak_equity_perp`, `daily_return_perp` (nullable).
- `trader_equity_intraday`: `account_value_perp` (nullable).
- Down: drop the new columns.

## 5. FE behavior

- Wallet header: `Account value = total_account_value`; sub-line `Perp · Spot available`; available margin = perp withdrawable + spot available; label perps metrics.
- Balances tab: USD values + spot total/available.
- Detail/performance fetch with `sync=1`; refetch DB metrics on mount + every 60s; show `synced` + `as_of`.
- Scanner/follows/groups/overview: label “Perp account value”; no spot aggregation yet.
- Positions/balances/activity stay live; WS positions; manual refresh.

## 6. Acceptance

- A wallet with spot-only funds shows a non-zero total account value.
- `total_account_value` matches `perp + spot_available` and is within tolerance of HL portfolio `allTime`.
- Same wallet/period metrics are identical across scanner, detail, follows, group member rows (DB canonical).
- `perps` vs `combined` performance differ (perp equity columns); group charts use perp equity.
- High-frequency wallets are not understated by live fills truncation.
- `metrics_source`/`as_of`/`is_partial` visible; no silent fallback.

## 7. Testing

- BE: migration 000056; sync writes perp/combined; `performanceSynced` mode + 24H intraday; balances spot valuation/total; group/overview perp equity; parity scanner/detail.
- FE: header total/breakdown, balances USD, no tab dependency, synced badge; unit + e2e.
- Compare against HL for spot-only, perps-only, both, high-frequency wallets.

## 8. Runtime sync cadence (admin API, no env)

- Scheduler base tick is 1m; wallet passes are gated per tier:
  - hot: `trader_sync_hot_interval_seconds` (default 1800, min 60, max 86400).
  - cold: `cold_interval` (24h, unchanged) for wallet passes.
- Equity refresh gates:
  - hot: `trader_portfolio_interval_seconds` (default 1800, min 60, max 86400).
  - cold: `trader_portfolio_cold_interval_seconds` (default 259200 = 72h, min 3600, max 1209600).
- `GET/PATCH /v1/admin/settings` (admin JWT) exposes the three fields; PATCH persists to `app_settings` and applies to the running sync service via callback (no restart).
- Startup seeds 1800/1800/259200 when absent; DB values win over config fallback.
