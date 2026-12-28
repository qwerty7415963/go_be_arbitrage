-- Rollback Strategy Bot owner scoping (contract v1.4 §4.9).
-- v1.3 schema required tenant_id NOT NULL; owner-only rows with NULL tenant_id
-- cannot be represented after rollback, so they are removed (cascades clean up
-- artifacts/runs/sessions).

DROP INDEX IF EXISTS idx_strategy_bots_owner_created;

DELETE FROM strategy_sessions WHERE tenant_id IS NULL;
DELETE FROM backtest_runs WHERE tenant_id IS NULL;
DELETE FROM strategy_bots WHERE tenant_id IS NULL;

ALTER TABLE strategy_sessions ALTER COLUMN tenant_id SET NOT NULL;
ALTER TABLE backtest_runs ALTER COLUMN tenant_id SET NOT NULL;
ALTER TABLE strategy_bots ALTER COLUMN tenant_id SET NOT NULL;
