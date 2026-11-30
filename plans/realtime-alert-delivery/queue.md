# Queue — realtime-alert-delivery (BE)

Batch 1: Implement contract v1.0 backend only.
- Branch: feat/realtime-alert-delivery-be
- Read contract: plans/realtime-alert-delivery/contract.md
- Read AGENTS.md, docs/BE_ARCHITECTURE.md, docs/TESTPLAN.md
- Implement notify_fill_cursor + migration up/down
- Add subscription budget manager and ack/error state to UserStream/TradeStream
- Add notify watched set matcher on public trades path
- Add REST enrichment queue and gap backfill
- Add admin realtime status endpoint
- Add feature flag defaults; no production env changes
- Add tests and update TESTPLAN
- Do not commit or push
