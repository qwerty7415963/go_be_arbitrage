Implement Phase 4 metric correctness per plans/phase-4-metric-correctness/contract.md v1.0.
Scope:
- Add pnl_source and roi_source to PeriodMetrics and migration 000046 (already present; verify).
- Populate source labels in recalcPeriod.
- recalcAll must continue through period errors and return joined error.
- ProfitFactor requires >=10 trades and >=1 loss.
- Group list/detail must both use cash-flow-adjusted TWR, same window, and ROI coverage.
- Add GroupStats.Funding, ROICoverage, WindowDays and GroupListItem.WindowDays.
- Keep existing API units; FE conversion stays centralized.
- Add orphan-cycle documentation/test and read-only shadow-compare test.
- Update TESTPLAN and docs if needed.
Constraints:
- Work only in go_be_arbitrage.
- Do not edit FE, contract, or plans/supervisor.
- Do not commit or push.
- Create branch feat/phase-4-metric-correctness-be from current working tree, preserving existing uncommitted changes.
- Run gofmt, go vet, targeted unit/integration tests.
- Report impl checkpoint to plans/phase-4-metric-correctness/checkpoints.md.
Placement: this machine (local), the user named it.