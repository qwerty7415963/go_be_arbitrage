# Phase 4 — Metric Correctness Contract v0.1

> **Status:** Approved — v1.0  
> **Date:** 2026-11-29  
> **Canonical:** `go_be_arbitrage/plans/phase-4-metric-correctness/contract.md`  
> **Mirror:** `FE_arbitrage/plans/phase-4-metric-correctness/contract.md` (byte-identical)  
> **Change control:** any change requires human approval + version bump + mirror sync.  
> **Implementation gate:** contract frozen; implementation requires a separate Phase 4 work order.

## 1. Scope & precedence

### 1.1 Goal

Make scanner and group metrics internally consistent, explainable, and reproducible:
- one clear source for display PnL/ROI;
- cash-flow-adjusted ROI/drawdown;
- consistent group list/detail results;
- explicit time windows and units;
- no silent metric loss in `recalcAll`;
- documented orphan-cycle and funding semantics.

### 1.2 In scope

- Scanner `trader_period_metrics` source fields and window semantics.
- Group list/detail ROI, drawdown, coverage, units.
- Profit Factor threshold alignment.
- `recalcAll` error handling.
- `roi` numeric widening migration.
- Orphan cycle marking.
- Funding separation.
- Read-only shadow compare.
- Contract/API updates needed for FE.

### 1.3 Out of scope

- No scanner quality filtering (Phase 5).
- No alert watermark changes (Phase 1).
- No realtime WS changes (Phase 3).
- No retention/partitioning (Phase 6).
- No new roadmap features (net exposure, activity feed).

### 1.4 Dependencies

- Phase 1 alert correctness should be live before production use of metric-driven alerts.
- Phase 3 is independent but may consume metric freshness.
- D1-D4 must be resolved before freeze.

## 2. Verified baseline (code, HEAD `7fd1d08` + Phase 3 work)

### 2.1 Scanner period metrics

- `trader_period_metrics.pnl` (display) uses fresh leaderboard PnL when available, else computed realized PnL (`sync.go:resolvePnL`).
- `trader_period_metrics.realized_pnl` always uses computed realized PnL.
- `trader_period_metrics.roi` uses fresh leaderboard ROI×100 when available, else `100 * realized_pnl / volume` (`sync.go:resolveROI`, `reconstruct.go:FallbackROIPct`).
- Freshness for both passthroughs: 24h (`LBRefFresh`).
- `recalcAll` rebuilds `1D`, `7D`, `30D`, `ALL` with lookbacks `24h`, `7d`, `30d`, `365d`.
- `ALL` is a 365-day rolling window, not lifetime.
- `recalcAll` stops at the first period error (`sync.go:509-513`).
- `roi` column is `NUMERIC(20,12)`; `profit_factor` was widened to `NUMERIC(30,12)` in migration 27.

### 2.2 Group metrics

- Group detail `Stats` uses TWR over aggregated daily equity and subtracts ledger cash flows when `transferFetcher` is configured.
- Group detail ROI is withheld unless every member has equity in window and cash flows resolve.
- Group list uses `TWRChain` over aggregated equity days but does **not** subtract ledger cash flows.
- Group list `ALL` uses 2 years (`now.AddDate(-2,0,0)`); group detail `ALL` uses 400 days.
- Group list ROI is always set when TWR exists; detail may be null.
- Group `ROI`/`win_rate` are fractions (e.g. 0.12); scanner `roi`/`win_rate` are percentage points (e.g. 12.0).
- Group `profit_factor` requires nonzero gross loss, at least one losing trade, and at least 10 trades.
- Group `win_rate` excludes breakeven.

### 2.3 Orphan cycle

- If history starts with a closing fill, `ApplyTradeFills` creates an `OpenCycle` with the wrong direction (`reconstruct.go:134-159`).
- PnL is still taken from `closedPnl`, but long/short attribution is wrong.

### 2.4 Funding

- Funding is tracked separately and never changes win/loss (`reconstruct.go`).
- Realized PnL excludes funding.
- Leaderboard PnL may include funding; this explains scanner/leaderboard divergence.

## 3. Resolved decisions

### D1 — Display PnL/ROI source: **both with source labels**

API must expose:
- `pnl_source`: `leaderboard | computed`
- `roi_source`: `leaderboard | fallback`

Rules:
- `pnl_source=leaderboard` only when leaderboard PnL is fresh.
- `roi_source=leaderboard` only when leaderboard ROI is fresh.
- FE must not present leaderboard PnL and fallback ROI as a single derived ratio.

### D2 — Funding and capital base: **funding included; ROI uses equity**

- Realized PnL includes funding.
- Scanner ROI fallback remains `100 * realized_pnl / volume` for compatibility, but group ROI uses equity/TWR, not volume.
- Funding must also be available as a separate field so users can explain leaderboard/computed divergence.

### D3 — Profit Factor no-loss handling: **null**

- `profit_factor = null` when there are no losing trades.
- No sentinel/cap value is introduced in Phase 4.
- If a no-loss wallet must remain filterable, FE handles display only; backend does not invent a numeric PF.

### D4 — Flip semantics: **keep current behavior**

- Current flip attribution remains: volume/PnL/fees stay on the old cycle; no event is emitted for the flip.
- Phase 4 only documents and tests this behavior.
- Any future change requires a separate decision and feature flag.

## 4. Proposed API changes

### 4.1 Scanner period metrics

Add source fields:

```json
{
  "pnl_source": "leaderboard | computed",
  "roi_source": "leaderboard | fallback"
}
```

Rules:
- `pnl_source=leaderboard` only when leaderboard PnL is fresh.
- `roi_source=leaderboard` only when leaderboard ROI is fresh.
- If either source is fallback/computed, FE must not present the pair as a single derived ratio.

### 4.2 Group stats

Add:

```json
{
  "roi_coverage": { "with_data": 49, "total": 50 },
  "window_days": 400
}
```

Rules:
- ROI is computed only when all members have equity in the window and cash flows resolve.
- If not all members have data, ROI and max drawdown are null and `partial=true`.
- Coverage is returned even when ROI is null.

### 4.3 Group list/detail consistency

Contract requires:
- same period maps to the same UTC window in list and detail;
- same cash-flow adjustment in both;
- same ROI null rule in both.

Proposed normalization:
- `1D`: current day only or last 24h? Contract must choose.
- `7D/30D/90D`: last N UTC days inclusive.
- `ALL`: choose one value for both list and detail; recommended 365 days to match scanner, or rename to `365D`.

### 4.4 Units

Phase 4 keeps existing API units to avoid a breaking change:
- scanner `roi`, `win_rate`: percentage points
- group `roi`, `win_rate`: fractions

FE must convert in one place only. A breaking standardization to percent is deferred to a later versioned change.

### 4.5 Profit Factor

Standardize both scanner and group:
- `null` when no losing trades;
- require at least 10 trades and at least 1 loss;
- if no-loss wallet is included in a filter, use a documented upper bound or exclude from PF sort.

### 4.6 Time window transparency

Every stats/list response should include:
- `from`
- `to`
- `window_days`
- `as_of`

## 5. Data/model changes

### 5.1 `recalcAll`

- Must not stop at first period error.
- Write remaining periods.
- Return joined error.
- Log per-period failure.

### 5.2 `roi` numeric widening

Migration:

```sql
ALTER TABLE trader_period_metrics
  ALTER COLUMN roi TYPE NUMERIC(30, 12);
```

Down migration reverses to `NUMERIC(20,12)`.

Risk: values already above 20,12 cannot be restored; down migration may fail. This must be documented.

### 5.3 Orphan cycle

- Keep current behavior for Phase 4 unless D4 changes.
- Add a marker/flag or test documenting that the first cycle may be synthetic when history is truncated.
- Do not silently include synthetic cycle in long/short win-rate without a flag.

### 5.4 Funding

- Keep realized PnL excluding funding unless D2 changes.
- Add separate funding metric/field to responses so users can explain leaderboard divergence.

### 5.5 Shadow compare

- Read-only job comparing incremental vs full recompute for canary wallets.
- Output daily/trade diffs.
- No canary increase without zero diff over multiple cycles.

## 6. Testing requirements

- Unit tests for `WinRate`, `ProfitFactor`, `FallbackROIPct`, window helpers.
- Integration tests with:
  - no losing trades
  - no trades
  - deposit/withdrawal mid-period
  - flip
  - truncated history
- Group list/detail equality test with cash flows.
- `recalcAll` partial failure test.
- ROI overflow boundary test.

## 7. Rollout

- Feature flag for any breaking unit/window change.
- Migration up/down required.
- No production migration execution in this phase.
- Docs updated to match code.

## 8. Open decisions

D1-D4 are resolved. No Phase 4 implementation blocker remains in this contract.

## 9. Version

- v1.0 — Approved, 2026-11-29. Contract frozen; implementation requires a separate Phase 4 work order.