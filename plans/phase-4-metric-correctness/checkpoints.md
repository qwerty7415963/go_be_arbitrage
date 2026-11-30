# Phase 4 Metric Correctness — Checkpoints

## BE

### Impl checkpoint — go_be_arbitrage
- Feature: phase-4-metric-correctness
- Contract version: v1.0
- Branch: feat/phase-4-metric-correctness-be
- Files changed: internal/trader/sync.go; internal/tradergroup/repository.go; docs/TESTPLAN.md; docs/BE_ARCHITECTURE.md; plans/phase-4-metric-correctness/checkpoints.md
- Migrations verified: 000046 (pnl_source, roi_source, roi NUMERIC(30,12))
- Changes:
  - recalcAll now continues through all periods and returns errors.Join.
  - recalcPeriod populates pnl_source/roi_source via resolvePnL/resolveROI.
  - ProfitFactor requires >=10 trades and >=1 loss (trader + tradergroup).
  - Group list/detail both use cash-flow-adjusted TWR, same UTC window, and ROI null rule.
  - GroupStats includes Funding, ROICoverage, WindowDays; GroupListItem includes WindowDays.
  - Orphan-cycle behavior documented/tested; shadow compare test present.
- Tests run: gofmt PASS; go vet ./... PASS; go build ./... PASS; go test -short trader/tradergroup PASS; integration trader/tradergroup PASS
- Known risks: D2 funding inclusion in realized PnL not changed (realized PnL still excludes funding; funding exposed separately).
- Open questions: none
