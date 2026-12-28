# Strategy Bot — Sessions

| role | sessionID | status | last batch |
|---|---|---|---|
| BE-impl | ses_d6dae3aa9ffePLErW230gJHNlQ | active | 5 (P3 — verified); 4 (P2 — verified); 2 (P1b — verified); 1 (P1a — verified) |
| FE-impl | ses_d6d65d8c0ffes415Qq6Pky6gm2 | active | 7 (P4b — verified); 6 (P4a — verified) |
| QA | — | queued | — |

Policy: one long-lived session per role per feature (v2.1). Follow-up = reuse sessionID. No commits/push by workers.
