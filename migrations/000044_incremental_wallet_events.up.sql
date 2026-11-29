-- Incremental wallet events / trade reconstruction state.

CREATE TABLE IF NOT EXISTS trader_wallet_event_state (
    venue_id UUID NOT NULL,
    wallet_address TEXT NOT NULL CHECK (wallet_address = lower(wallet_address)),
    coin TEXT NOT NULL,
    net_position NUMERIC(30, 12) NOT NULL DEFAULT 0,
    last_filled_at TIMESTAMPTZ NULL,
    last_filled_tid BIGINT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (venue_id, wallet_address, coin),
    FOREIGN KEY (venue_id, wallet_address)
        REFERENCES trader_registry (venue_id, wallet_address) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS trader_wallet_cycle_state (
    venue_id UUID NOT NULL,
    wallet_address TEXT NOT NULL CHECK (wallet_address = lower(wallet_address)),
    market TEXT NOT NULL,
    net_position NUMERIC(30, 12) NOT NULL DEFAULT 0,
    has_open BOOLEAN NOT NULL DEFAULT FALSE,
    open_long BOOLEAN NOT NULL DEFAULT FALSE,
    open_time TIMESTAMPTZ NULL,
    volume NUMERIC(30, 12) NOT NULL DEFAULT 0,
    pnl NUMERIC(30, 12) NOT NULL DEFAULT 0,
    fees NUMERIC(30, 12) NOT NULL DEFAULT 0,
    fills INT NOT NULL DEFAULT 0,
    open_qty NUMERIC(30, 12) NOT NULL DEFAULT 0,
    open_notional NUMERIC(30, 12) NOT NULL DEFAULT 0,
    close_qty NUMERIC(30, 12) NOT NULL DEFAULT 0,
    close_notional NUMERIC(30, 12) NOT NULL DEFAULT 0,
    last_filled_at TIMESTAMPTZ NULL,
    last_filled_tid BIGINT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (venue_id, wallet_address, market),
    FOREIGN KEY (venue_id, wallet_address)
        REFERENCES trader_registry (venue_id, wallet_address) ON DELETE CASCADE
);

ALTER TABLE trader_sync_state
    ADD COLUMN IF NOT EXISTS needs_reprocess BOOLEAN NOT NULL DEFAULT FALSE;

CREATE INDEX IF NOT EXISTS idx_fill_buffer_wallet_market_time
    ON trader_fill_buffer (venue_id, wallet_address, market, filled_at, exchange_tid);

CREATE INDEX IF NOT EXISTS idx_wallet_event_wallet_market_time
    ON trader_wallet_event (venue_id, wallet_address, coin, occurred_at DESC, id DESC);

CREATE TABLE IF NOT EXISTS trader_incremental_backfill_progress (
    id BIGSERIAL PRIMARY KEY,
    task_name TEXT NOT NULL,
    venue_id UUID NULL,
    wallet_address TEXT NULL,
    rows_processed BIGINT NOT NULL DEFAULT 0,
    status TEXT NOT NULL DEFAULT 'pending',
    last_processed_at TIMESTAMPTZ NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
