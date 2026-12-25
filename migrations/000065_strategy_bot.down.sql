-- Rollback Strategy Bot (TS -> WASM) P1 schema — contract v1.1 §4.2.

-- strategy_bots.artifact_id <-> strategy_artifacts.strategy_id is a circular FK;
-- drop the forward reference before dropping either table.
ALTER TABLE IF EXISTS strategy_bots DROP CONSTRAINT IF EXISTS strategy_bots_artifact_id_fkey;

DROP TABLE IF EXISTS ohlcv;
DROP TABLE IF EXISTS instrument_liquidity;
DROP TABLE IF EXISTS venue_fee_schedule;
DROP TABLE IF EXISTS backtest_equity;
DROP TABLE IF EXISTS backtest_trades;
DROP TABLE IF EXISTS backtest_runs;
DROP TABLE IF EXISTS strategy_artifacts;
DROP TABLE IF EXISTS strategy_bots;
