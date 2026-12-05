-- 000054 down: restore the pre-partition plain tables, copying all data back
-- and recreating the original constraints and indexes. The `_old` backups
-- created by 000054.up are dropped here (data is taken from the live
-- partitioned parents, which an up migration guarantees are complete).

-- The wallet-event sequence now belongs to the partitioned parent; detach it
-- before that parent is dropped so the restored plain table can keep using it.
ALTER SEQUENCE IF EXISTS trader_wallet_event_id_seq OWNED BY NONE;

-- Remove the up-migration backups (and any leftover restore tables) so their
-- original index/constraint names are free for the restored tables.
DROP TABLE IF EXISTS trader_fill_buffer_old;
DROP TABLE IF EXISTS trader_wallet_event_old;
DROP TABLE IF EXISTS trader_trades_old;
DROP TABLE IF EXISTS trader_fill_buffer_restored;
DROP TABLE IF EXISTS trader_wallet_event_restored;
DROP TABLE IF EXISTS trader_trades_restored;

-- =========================================================================
-- trader_fill_buffer
-- =========================================================================
CREATE TABLE trader_fill_buffer_restored (
    venue_id UUID NOT NULL,
    wallet_address TEXT NOT NULL,
    market TEXT NOT NULL,
    exchange_tid BIGINT NOT NULL,
    filled_at TIMESTAMPTZ NOT NULL,
    side TEXT NOT NULL CHECK (side IN ('BUY', 'SELL')),
    quantity NUMERIC(30, 12) NOT NULL,
    price NUMERIC(30, 12) NOT NULL,
    closed_pnl NUMERIC(30, 12) NOT NULL DEFAULT 0,
    fee NUMERIC(30, 12) NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT trader_fill_buffer_venue_id_wallet_address_market_exchange__key
        UNIQUE (venue_id, wallet_address, market, exchange_tid),
    CONSTRAINT trader_fill_buffer_venue_id_wallet_address_fkey
        FOREIGN KEY (venue_id, wallet_address)
        REFERENCES trader_registry (venue_id, wallet_address) ON DELETE CASCADE
);

INSERT INTO trader_fill_buffer_restored
    (venue_id, wallet_address, market, exchange_tid, filled_at, side,
     quantity, price, closed_pnl, fee, created_at)
SELECT venue_id, wallet_address, market, exchange_tid, filled_at, side,
       quantity, price, closed_pnl, fee, created_at
FROM trader_fill_buffer
ON CONFLICT DO NOTHING;

DROP TABLE IF EXISTS trader_fill_buffer;
ALTER TABLE trader_fill_buffer_restored RENAME TO trader_fill_buffer;

CREATE INDEX IF NOT EXISTS idx_trader_fill_buffer_wallet_time
    ON trader_fill_buffer (venue_id, wallet_address, filled_at);
CREATE INDEX IF NOT EXISTS idx_fill_buffer_wallet_market_time
    ON trader_fill_buffer (venue_id, wallet_address, market, filled_at, exchange_tid);

-- =========================================================================
-- trader_wallet_event
-- =========================================================================
CREATE TABLE trader_wallet_event_restored (
    id BIGINT NOT NULL DEFAULT nextval('trader_wallet_event_id_seq'),
    venue_id UUID NOT NULL REFERENCES venues(id),
    wallet_address TEXT NOT NULL CHECK (wallet_address = lower(wallet_address)),
    coin TEXT NOT NULL,
    event_type TEXT NOT NULL CHECK (event_type IN
        ('position_opened','position_increased','position_reduced','position_closed')),
    size_delta NUMERIC(30,12) NOT NULL,
    price NUMERIC(30,12) NULL,
    realized_pnl NUMERIC(30,12) NULL,
    occurred_at TIMESTAMPTZ NOT NULL,
    dedup_key TEXT NOT NULL,
    CONSTRAINT trader_wallet_event_pkey PRIMARY KEY (id),
    CONSTRAINT trader_wallet_event_dedup_key_key UNIQUE (dedup_key),
    CONSTRAINT trader_wallet_event_venue_id_wallet_address_fkey
        FOREIGN KEY (venue_id, wallet_address)
        REFERENCES trader_registry (venue_id, wallet_address) ON DELETE CASCADE
);

INSERT INTO trader_wallet_event_restored
    (id, venue_id, wallet_address, coin, event_type, size_delta, price,
     realized_pnl, occurred_at, dedup_key)
SELECT id, venue_id, wallet_address, coin, event_type, size_delta, price,
       realized_pnl, occurred_at, dedup_key
FROM trader_wallet_event
ON CONFLICT DO NOTHING;

DROP TABLE IF EXISTS trader_wallet_event;
ALTER TABLE trader_wallet_event_restored RENAME TO trader_wallet_event;
ALTER SEQUENCE trader_wallet_event_id_seq OWNED BY trader_wallet_event.id;

CREATE INDEX IF NOT EXISTS idx_trader_wallet_event_wallet
    ON trader_wallet_event (venue_id, wallet_address, occurred_at DESC);
CREATE INDEX IF NOT EXISTS idx_trader_wallet_event_time
    ON trader_wallet_event (occurred_at DESC);
CREATE INDEX IF NOT EXISTS idx_wallet_event_wallet_market_time
    ON trader_wallet_event (venue_id, wallet_address, coin, occurred_at DESC, id DESC);

-- =========================================================================
-- trader_trades
-- =========================================================================
CREATE TABLE trader_trades_restored (
    venue_id UUID NOT NULL,
    wallet_address TEXT NOT NULL CHECK (wallet_address = lower(wallet_address)),
    market TEXT NOT NULL,
    side TEXT NOT NULL CHECK (side IN ('LONG', 'SHORT')),
    opened_at TIMESTAMPTZ NOT NULL,
    closed_at TIMESTAMPTZ NOT NULL,
    volume NUMERIC(30,12) NOT NULL,
    pnl NUMERIC(30,12) NOT NULL,
    fees NUMERIC(30,12) NOT NULL,
    fills INT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    entry_price NUMERIC(30,12),
    exit_price NUMERIC(30,12),
    size NUMERIC(30,12),
    CONSTRAINT trader_trades_pkey
        PRIMARY KEY (venue_id, wallet_address, market, opened_at, closed_at),
    CONSTRAINT trader_trades_venue_id_wallet_address_fkey
        FOREIGN KEY (venue_id, wallet_address)
        REFERENCES trader_registry (venue_id, wallet_address) ON DELETE CASCADE
);

INSERT INTO trader_trades_restored
    (venue_id, wallet_address, market, side, opened_at, closed_at, volume,
     pnl, fees, fills, updated_at, entry_price, exit_price, size)
SELECT venue_id, wallet_address, market, side, opened_at, closed_at, volume,
       pnl, fees, fills, updated_at, entry_price, exit_price, size
FROM trader_trades
ON CONFLICT DO NOTHING;

DROP TABLE IF EXISTS trader_trades;
ALTER TABLE trader_trades_restored RENAME TO trader_trades;

CREATE INDEX IF NOT EXISTS idx_trader_trades_wallet_closed
    ON trader_trades (venue_id, wallet_address, closed_at DESC);
CREATE INDEX IF NOT EXISTS idx_trader_trades_market_closed
    ON trader_trades (venue_id, market, closed_at DESC);
