-- Rollup data is derived and disposable; drop the table + indexes.
DROP INDEX IF EXISTS idx_trader_positions_venue_coin;
DROP INDEX IF EXISTS idx_market_daily_date;
DROP INDEX IF EXISTS idx_market_daily_market_date;
DROP TABLE IF EXISTS trader_market_daily_stats;
