DROP TABLE IF EXISTS trader_incremental_backfill_progress;
DROP INDEX IF EXISTS idx_wallet_event_wallet_market_time;
DROP INDEX IF EXISTS idx_fill_buffer_wallet_market_time;
ALTER TABLE trader_sync_state DROP COLUMN IF EXISTS needs_reprocess;
DROP TABLE IF EXISTS trader_wallet_cycle_state;
DROP TABLE IF EXISTS trader_wallet_event_state;
