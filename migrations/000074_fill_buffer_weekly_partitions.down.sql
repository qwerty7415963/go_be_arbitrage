-- 000074 down: restore the monthly partitioned table shape.
-- Case A (pre-000075): trader_fill_buffer_old still exists -> swap back the
-- preserved 000054 monthly table and drop the weekly parent.
-- Case B (post-000075, _old dropped): rebuild a monthly-partitioned parent
-- (trader_fill_buffer_new, same schema/indexes as 000054) from the weekly
-- rows, then drop the weekly parent and rename the new one into place.
-- Children are named trader_fill_buffer_YYYYMM while weekly children are
-- trader_fill_buffer_YYYYwWW, so names do not collide.
DO $$
DECLARE
    start_month date;
    end_month date;
    m date;
    part_name text;
BEGIN
    IF to_regclass('trader_fill_buffer_old') IS NOT NULL THEN
        ALTER TABLE trader_fill_buffer RENAME TO trader_fill_buffer_weekly;
        ALTER TABLE trader_fill_buffer_old RENAME TO trader_fill_buffer;
        DROP TABLE IF EXISTS trader_fill_buffer_weekly CASCADE;
    ELSIF EXISTS (
        SELECT 1
          FROM pg_inherits i
          JOIN pg_class c ON c.oid = i.inhrelid
          JOIN pg_class p ON p.oid = i.inhparent
         WHERE p.relname = 'trader_fill_buffer'
           AND c.relname ~ '^trader_fill_buffer_[0-9]{4}w[0-9]{2}$'
    ) THEN
        DROP TABLE IF EXISTS trader_fill_buffer_new CASCADE;
        CREATE TABLE trader_fill_buffer_new (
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

        SELECT LEAST(
                 COALESCE(date_trunc('month', min(filled_at) AT TIME ZONE 'UTC')::date,
                          date_trunc('month', now() AT TIME ZONE 'UTC')::date),
                 (date_trunc('month', now() AT TIME ZONE 'UTC')::date - interval '13 months')::date
               )
          INTO start_month FROM trader_fill_buffer;
        SELECT GREATEST(
                 date_trunc('month', now() AT TIME ZONE 'UTC')::date + interval '3 months',
                 COALESCE(date_trunc('month', max(filled_at) AT TIME ZONE 'UTC')::date + interval '1 month',
                          date_trunc('month', now() AT TIME ZONE 'UTC')::date + interval '3 months')
               )::date
          INTO end_month FROM trader_fill_buffer;

        m := start_month;
        WHILE m < end_month LOOP
            part_name := 'trader_fill_buffer_' || to_char(m, 'YYYYMM');
            EXECUTE format(
                'CREATE TABLE IF NOT EXISTS %I PARTITION OF trader_fill_buffer_new FOR VALUES FROM (%L::timestamptz) TO (%L::timestamptz)',
                part_name,
                m::text || ' 00:00:00+00',
                (m + interval '1 month')::date::text || ' 00:00:00+00');
            m := (m + interval '1 month')::date;
        END LOOP;

        INSERT INTO trader_fill_buffer_new
            (venue_id, wallet_address, market, exchange_tid, filled_at, side,
             quantity, price, closed_pnl, fee, created_at)
        SELECT venue_id, wallet_address, market, exchange_tid, filled_at, side,
               quantity, price, closed_pnl, fee, created_at
        FROM trader_fill_buffer
        ON CONFLICT DO NOTHING;

        DROP TABLE trader_fill_buffer CASCADE;
        ALTER TABLE trader_fill_buffer_new RENAME TO trader_fill_buffer;

        CREATE INDEX IF NOT EXISTS idx_trader_fill_buffer_wallet_time
            ON trader_fill_buffer (venue_id, wallet_address, filled_at);
        CREATE INDEX IF NOT EXISTS idx_fill_buffer_wallet_market_time
            ON trader_fill_buffer (venue_id, wallet_address, market, filled_at, exchange_tid);
    END IF;
END $$;
