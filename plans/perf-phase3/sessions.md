# Perf Phase 3 — Sessions

| role | dispatchId | taskId | model | status | last batch |
| --- | --- | --- | --- | --- | --- |
| BE-impl | `ctx_ef38d61a0517` | `task_7c1626716961` | `opencode-go/deepseek-v4.1-flash` | done (batch 1) | 1 |
| BE F1 fix | `ctx_825dece8c246` | `task_c6ed2728d304` | `opencode-go/deepseek-v4.1-flash` | done (version guard + dirty requeue) | 1-fix |
| BE cold series | `ctx_1e1c1cf4f1dd` | `task_7cc4c567fb0f` | `opencode-go/deepseek-v4.1-flash` | done (query rewrite, cold p95 1.06s) | 1-cold |
| QA | `ctx_5875512d73fa` | `task_148638daf022` | `opencode-go/deepseek-v4.1-flash` | done (FAIL F1; fixed by BE) | 2 |
| QA re-verify F1 | `ctx_5b4cd5608ba3` | `task_e6df6d97a804` | `opencode-go/subq-savant-1.4-free` | done (PASS) | 2-reverify |
| QA final cold | `ctx_bbb929cb1f24` | `task_77e86db063c3` | `opencode-go/subq-savant-1.4-free` | done (PASS) | 2-final |

Run: `run_46e9f3a18352` (local Orca). Workspace: `049b7922-0927-45f1-af24-4c5f3016df49::C:/Users/admin/orca/workspaces/go_be_arbitrage/perf-phase3`.

Notes:
- Worktree based on `dev` at contract commit `dd16483`; workers must not commit/push.
- Contract v1.0 frozen: group summary read model + cold overview/bucket optimization. API/DTO/FE/Swagger unchanged; no CI changes.
- Phase 4 candidates (400-day ALL, further compare work) are out of scope.
