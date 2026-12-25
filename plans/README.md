# Backend Plans

Active feature plans only. Completed features are deleted (git history + `docs/TESTPLAN.md` +
`docs/PERFORMANCE.md` keep the decisions/evidence); there is no `plans/archive/`.

| Path | Role |
|---|---|
| `supervisor/` | Canonical Orchestrator v2.1 process docs (mirrored in `FE_arbitrage/plans/supervisor/`). |
| `copy-trade/` | Active: remaining pre-flag items (contract §17). |
| `pg-write-optimization/` | Active: 3C deferred pending evidence; DB checks pending. |
| `strategy-bot/` | Active: WIP. |
| `top-nav-d3/` | Active: FE header/nav work in progress (FE-only). |
| `realtime-alert-delivery/` | Pending close-out confirmation (runtime integration note in checkpoint). |

Rules: one folder per feature, no loose plan files at `plans/` root; delete the folder as soon as
the feature is done. Mirror `contract.md` in FE only for active cross-repo features.
