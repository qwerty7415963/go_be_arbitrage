-- 000075: drop the preserved pre-000074 trader_fill_buffer_old backup table
-- once parity with the weekly-partitioned trader_fill_buffer is verified for
-- the retention window (last 21 days).
DO $$
DECLARE missing bigint;
BEGIN
    IF to_regclass('trader_fill_buffer_old') IS NOT NULL THEN
        SELECT count(*) INTO missing
          FROM trader_fill_buffer_old o
         WHERE o.filled_at >= now() - interval '21 days'
           AND NOT EXISTS (
               SELECT 1 FROM trader_fill_buffer n
                WHERE n.venue_id = o.venue_id
                  AND n.wallet_address = o.wallet_address
                  AND n.market = o.market
                  AND n.exchange_tid = o.exchange_tid
                  AND n.filled_at = o.filled_at);
        IF missing > 0 THEN
            RAISE EXCEPTION 'trader_fill_buffer_old has % rows missing from trader_fill_buffer', missing;
        END IF;
        DROP TABLE trader_fill_buffer_old;
        -- The old table owned the canonical index names (renamed along with it
        -- in 000074), so 000074's CREATE INDEX IF NOT EXISTS was skipped.
        -- Recreate the functional indexes on the weekly-partitioned parent now
        -- that the names are free.
        CREATE INDEX IF NOT EXISTS idx_trader_fill_buffer_wallet_time
            ON trader_fill_buffer (venue_id, wallet_address, filled_at);
        CREATE INDEX IF NOT EXISTS idx_fill_buffer_wallet_market_time
            ON trader_fill_buffer (venue_id, wallet_address, market, filled_at, exchange_tid);
    END IF;
END $$;
