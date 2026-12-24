-- 000074: convert trader_fill_buffer from monthly to weekly (ISO week, Monday
-- 00:00 UTC) RANGE partitions. trader_wallet_event / trader_trades stay monthly.
--
-- Strategy: build trader_fill_buffer_partitioned with weekly children covering
-- the retained range (oldest existing row .. future + 2 weeks), copy rows, swap
-- names, keep the previous table as trader_fill_buffer_old (not dropped) until
-- Phase 4 verification. Recreate functional indexes on the new parent.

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
    start_week date;
    end_week date;
    w date;
    part_name text;
BEGIN
    SELECT COALESCE(
             date_trunc('week', min(filled_at) AT TIME ZONE 'UTC')::date,
             date_trunc('week', now() AT TIME ZONE 'UTC')::date
           )
      INTO start_week FROM trader_fill_buffer;
    -- also cover at least the last 14 days of retention even if table empty
    IF start_week > (date_trunc('week', now() AT TIME ZONE 'UTC')::date - interval '3 weeks')::date THEN
        start_week := (date_trunc('week', now() AT TIME ZONE 'UTC')::date - interval '3 weeks')::date;
    END IF;
    SELECT GREATEST(
             date_trunc('week', now() AT TIME ZONE 'UTC')::date + interval '2 weeks',
             COALESCE(date_trunc('week', max(filled_at) AT TIME ZONE 'UTC')::date + interval '1 week',
                      date_trunc('week', now() AT TIME ZONE 'UTC')::date + interval '2 weeks')
           )::date
      INTO end_week FROM trader_fill_buffer;
    w := start_week;
    WHILE w < end_week LOOP
        part_name := 'trader_fill_buffer_' || to_char(w, 'IYYY') || 'w' || to_char(w, 'IW');
        EXECUTE format(
            'CREATE TABLE IF NOT EXISTS %I PARTITION OF trader_fill_buffer_partitioned FOR VALUES FROM (%L::timestamptz) TO (%L::timestamptz)',
            part_name,
            w::text || ' 00:00:00+00',
            (w + interval '7 days')::date::text || ' 00:00:00+00');
        w := (w + interval '7 days')::date;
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

CREATE INDEX IF NOT EXISTS idx_trader_fill_buffer_wallet_time
    ON trader_fill_buffer (venue_id, wallet_address, filled_at);
CREATE INDEX IF NOT EXISTS idx_fill_buffer_wallet_market_time
    ON trader_fill_buffer (venue_id, wallet_address, market, filled_at, exchange_tid);
