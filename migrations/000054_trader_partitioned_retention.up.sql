-- 000054: convert the trader time-series tables to monthly RANGE partitions
-- and switch retention to partition drops (contract §4, D5–D7).
--
-- Partition keys:
--   trader_fill_buffer   -> filled_at
--   trader_wallet_event  -> occurred_at
--   trader_trades        -> closed_at
--
-- Strategy: build a `<name>_partitioned` parent, create monthly children from
-- 13 months back (covering the 365-day backfill) or the oldest existing row,
-- through the current month + 2 (plus any future month already present), copy
-- the rows, then swap names. The copy runs in the same migration transaction,
-- so the pre-partition table is dropped once the new parent fully owns the
-- data; 000054.down rebuilds a plain table from the partitioned parent.
--
-- Unique/primary keys are widened with the partition key where PostgreSQL
-- requires it (D6). trader_wallet_event keeps BIGSERIAL ids (D4): the new
-- default reuses the existing sequence so ids and sequence state survive.

-- =========================================================================
-- trader_fill_buffer (partition key: filled_at)
-- =========================================================================
CREATE TABLE IF NOT EXISTS trader_fill_buffer_partitioned (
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
    UNIQUE (venue_id, wallet_address, market, exchange_tid, filled_at),
    FOREIGN KEY (venue_id, wallet_address)
        REFERENCES trader_registry (venue_id, wallet_address) ON DELETE CASCADE
) PARTITION BY RANGE (filled_at);

DO $$
DECLARE
    start_month date;
    end_month date;
    m date;
    part_name text;
BEGIN
    SELECT LEAST(
             COALESCE(date_trunc('month', min(filled_at) AT TIME ZONE 'UTC')::date,
                      date_trunc('month', now() AT TIME ZONE 'UTC')::date),
             (date_trunc('month', now() AT TIME ZONE 'UTC')::date - interval '13 months')::date
           )
      INTO start_month FROM trader_fill_buffer;
    SELECT GREATEST(
             date_trunc('month', now() AT TIME ZONE 'UTC')::date + interval '3 months',
             date_trunc('month', max(filled_at) AT TIME ZONE 'UTC')::date + interval '1 month'
           )::date
      INTO end_month FROM trader_fill_buffer;
    m := start_month;
    WHILE m < end_month LOOP
        part_name := 'trader_fill_buffer_' || to_char(m, 'YYYYMM');
        EXECUTE format(
            'CREATE TABLE IF NOT EXISTS %I PARTITION OF trader_fill_buffer_partitioned FOR VALUES FROM (%L::timestamptz) TO (%L::timestamptz)',
            part_name,
            m::text || ' 00:00:00+00',
            (m + interval '1 month')::date::text || ' 00:00:00+00');
        m := (m + interval '1 month')::date;
    END LOOP;
END $$;

INSERT INTO trader_fill_buffer_partitioned
    (venue_id, wallet_address, market, exchange_tid, filled_at, side,
     quantity, price, closed_pnl, fee, created_at)
SELECT venue_id, wallet_address, market, exchange_tid, filled_at, side,
       quantity, price, closed_pnl, fee, created_at
FROM trader_fill_buffer
ON CONFLICT DO NOTHING;

ALTER TABLE trader_fill_buffer RENAME TO trader_fill_buffer_old;
ALTER TABLE trader_fill_buffer_partitioned RENAME TO trader_fill_buffer;

-- Free canonical index names held by the backup table, then recreate every
-- pre-000054 index as a partitioned parent index.
DROP TABLE trader_fill_buffer_old;

CREATE INDEX IF NOT EXISTS idx_trader_fill_buffer_wallet_time
    ON trader_fill_buffer (venue_id, wallet_address, filled_at);
CREATE INDEX IF NOT EXISTS idx_fill_buffer_wallet_market_time
    ON trader_fill_buffer (venue_id, wallet_address, market, filled_at, exchange_tid);

-- =========================================================================
-- trader_wallet_event (partition key: occurred_at)
-- =========================================================================
CREATE TABLE IF NOT EXISTS trader_wallet_event_partitioned (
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
    PRIMARY KEY (id, occurred_at),
    UNIQUE (dedup_key, occurred_at),
    FOREIGN KEY (venue_id, wallet_address)
        REFERENCES trader_registry (venue_id, wallet_address) ON DELETE CASCADE
) PARTITION BY RANGE (occurred_at);

DO $$
DECLARE
    start_month date;
    end_month date;
    m date;
    part_name text;
BEGIN
    SELECT LEAST(
             COALESCE(date_trunc('month', min(occurred_at) AT TIME ZONE 'UTC')::date,
                      date_trunc('month', now() AT TIME ZONE 'UTC')::date),
             (date_trunc('month', now() AT TIME ZONE 'UTC')::date - interval '13 months')::date
           )
      INTO start_month FROM trader_wallet_event;
    SELECT GREATEST(
             date_trunc('month', now() AT TIME ZONE 'UTC')::date + interval '3 months',
             date_trunc('month', max(occurred_at) AT TIME ZONE 'UTC')::date + interval '1 month'
           )::date
      INTO end_month FROM trader_wallet_event;
    m := start_month;
    WHILE m < end_month LOOP
        part_name := 'trader_wallet_event_' || to_char(m, 'YYYYMM');
        EXECUTE format(
            'CREATE TABLE IF NOT EXISTS %I PARTITION OF trader_wallet_event_partitioned FOR VALUES FROM (%L::timestamptz) TO (%L::timestamptz)',
            part_name,
            m::text || ' 00:00:00+00',
            (m + interval '1 month')::date::text || ' 00:00:00+00');
        m := (m + interval '1 month')::date;
    END LOOP;
END $$;

INSERT INTO trader_wallet_event_partitioned
    (id, venue_id, wallet_address, coin, event_type, size_delta, price,
     realized_pnl, occurred_at, dedup_key)
SELECT id, venue_id, wallet_address, coin, event_type, size_delta, price,
       realized_pnl, occurred_at, dedup_key
FROM trader_wallet_event
ON CONFLICT DO NOTHING;

ALTER TABLE trader_wallet_event RENAME TO trader_wallet_event_old;
ALTER TABLE trader_wallet_event_partitioned RENAME TO trader_wallet_event;

-- Keep the existing sequence canonical and owned by the new parent.
ALTER SEQUENCE trader_wallet_event_id_seq OWNED BY NONE;
DROP TABLE trader_wallet_event_old;
ALTER SEQUENCE trader_wallet_event_id_seq OWNED BY trader_wallet_event.id;

-- idx_trader_wallet_event_time is intentionally not recreated (contract §4.4).
CREATE INDEX IF NOT EXISTS idx_trader_wallet_event_wallet
    ON trader_wallet_event (venue_id, wallet_address, occurred_at DESC);
CREATE INDEX IF NOT EXISTS idx_wallet_event_wallet_market_time
    ON trader_wallet_event (venue_id, wallet_address, coin, occurred_at DESC, id DESC);

-- =========================================================================
-- trader_trades (partition key: closed_at)
-- =========================================================================
CREATE TABLE IF NOT EXISTS trader_trades_partitioned (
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
    PRIMARY KEY (venue_id, wallet_address, market, opened_at, closed_at),
    FOREIGN KEY (venue_id, wallet_address)
        REFERENCES trader_registry (venue_id, wallet_address) ON DELETE CASCADE
) PARTITION BY RANGE (closed_at);

DO $$
DECLARE
    start_month date;
    end_month date;
    m date;
    part_name text;
BEGIN
    SELECT LEAST(
             COALESCE(date_trunc('month', min(closed_at) AT TIME ZONE 'UTC')::date,
                      date_trunc('month', now() AT TIME ZONE 'UTC')::date),
             (date_trunc('month', now() AT TIME ZONE 'UTC')::date - interval '13 months')::date
           )
      INTO start_month FROM trader_trades;
    SELECT GREATEST(
             date_trunc('month', now() AT TIME ZONE 'UTC')::date + interval '3 months',
             date_trunc('month', max(closed_at) AT TIME ZONE 'UTC')::date + interval '1 month'
           )::date
      INTO end_month FROM trader_trades;
    m := start_month;
    WHILE m < end_month LOOP
        part_name := 'trader_trades_' || to_char(m, 'YYYYMM');
        EXECUTE format(
            'CREATE TABLE IF NOT EXISTS %I PARTITION OF trader_trades_partitioned FOR VALUES FROM (%L::timestamptz) TO (%L::timestamptz)',
            part_name,
            m::text || ' 00:00:00+00',
            (m + interval '1 month')::date::text || ' 00:00:00+00');
        m := (m + interval '1 month')::date;
    END LOOP;
END $$;

INSERT INTO trader_trades_partitioned
    (venue_id, wallet_address, market, side, opened_at, closed_at, volume,
     pnl, fees, fills, updated_at, entry_price, exit_price, size)
SELECT venue_id, wallet_address, market, side, opened_at, closed_at, volume,
       pnl, fees, fills, updated_at, entry_price, exit_price, size
FROM trader_trades
ON CONFLICT DO NOTHING;

ALTER TABLE trader_trades RENAME TO trader_trades_old;
ALTER TABLE trader_trades_partitioned RENAME TO trader_trades;

DROP TABLE trader_trades_old;

CREATE INDEX IF NOT EXISTS idx_trader_trades_wallet_closed
    ON trader_trades (venue_id, wallet_address, closed_at DESC);
CREATE INDEX IF NOT EXISTS idx_trader_trades_market_closed
    ON trader_trades (venue_id, market, closed_at DESC);
