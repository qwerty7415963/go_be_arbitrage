-- Strategy Bot owner scoping fix (contract v1.4 §4.9): self-registered users
-- have users.tenant_id = NULL, so tenant_id becomes nullable/best-effort and
-- ownership is keyed by strategy_bots.created_by.

ALTER TABLE strategy_bots ALTER COLUMN tenant_id DROP NOT NULL;
ALTER TABLE backtest_runs ALTER COLUMN tenant_id DROP NOT NULL;
ALTER TABLE strategy_sessions ALTER COLUMN tenant_id DROP NOT NULL;

CREATE INDEX IF NOT EXISTS idx_strategy_bots_owner_created
    ON strategy_bots (created_by, created_at DESC);
