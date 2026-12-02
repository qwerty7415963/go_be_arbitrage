-- Down migration for 000047: recreate the legacy notify_fill_cursor table.
CREATE TABLE IF NOT EXISTS notify_fill_cursor (
    venue_id UUID NOT NULL,
    wallet_address TEXT NOT NULL CHECK (wallet_address = lower(wallet_address)),
    last_trade_time TIMESTAMPTZ NULL,
    last_coin TEXT NULL,
    last_tid BIGINT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (venue_id, wallet_address),
    FOREIGN KEY (venue_id, wallet_address)
        REFERENCES trader_registry (venue_id, wallet_address) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_notify_fill_cursor_updated
    ON notify_fill_cursor (updated_at);
