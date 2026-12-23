CREATE TABLE IF NOT EXISTS trader_group_summary_versions (
    group_id UUID PRIMARY KEY REFERENCES trader_groups(id) ON DELETE CASCADE,
    version  BIGINT NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS trader_group_summaries (
    group_id        UUID NOT NULL REFERENCES trader_groups(id) ON DELETE CASCADE,
    period          TEXT NOT NULL CHECK (period IN ('1D','7D','30D','90D','ALL')),
    member_count    INT NOT NULL DEFAULT 0,
    window_days     INT NOT NULL DEFAULT 0,
    account_value   NUMERIC(30,12) NULL,
    unrealized_pnl  NUMERIC(30,12) NULL,
    roi             NUMERIC(20,12) NULL,
    volume          NUMERIC(30,12) NULL,
    open_positions  INT NOT NULL DEFAULT 0,
    win_rate        NUMERIC(20,12) NULL,
    data_status     TEXT NOT NULL,
    partial         BOOLEAN NOT NULL DEFAULT FALSE,
    missing_wallets INT NOT NULL DEFAULT 0,
    computed_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (group_id, period)
);
CREATE INDEX IF NOT EXISTS idx_group_summaries_computed_at
    ON trader_group_summaries (computed_at);

-- Any summaries created before the version guard existed cannot be trusted
-- against the current membership state until refreshed with a version token.
DELETE FROM trader_group_summaries;

CREATE INDEX IF NOT EXISTS idx_equity_wallet_date_perp
    ON trader_equity_daily (venue_id, wallet_address, stat_date DESC)
    INCLUDE (end_equity, end_equity_perp);
