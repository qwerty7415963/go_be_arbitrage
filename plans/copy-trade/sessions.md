# Copy Trade — Sessions

| role | sessionID | status | last batch |
|---|---|---|---|
| BE-impl | (cancelled mid-run; completed + verified in orchestrator session) | done | 1 |
| FE-impl | ses_da4829979ffe3nUUOAdQtFU5ay | done | 1 |
| QA | — | queued | — |

Policy: one long-lived session per role per feature (v2.1). Follow-up = reuse sessionID. No commits/push by workers.
