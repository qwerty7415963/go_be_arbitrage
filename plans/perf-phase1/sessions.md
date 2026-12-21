# Perf Phase 1 — Sessions

| role | dispatchId | taskId | model | status | last batch |
| --- | --- | --- | --- | --- | --- |
| BE-impl | pending | pending | pending | queued | 1 |
| QA | pending | pending | pending | queued | 2 |

Policy: one long-lived session per role per feature (v2.1). Workers and QA never commit or push.
