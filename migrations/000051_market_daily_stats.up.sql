-- Market detail performance: pre-aggregated per (venue, market, wallet, UTC day)
-- rollup so market wallets reads never GROUP BY raw trader_trades.
CREATE TABLE IF NOT EXISTS trader_market_daily_stats (
  venue_id       UUID NOT NULL,
  market         TEXT NOT NULL,
  wallet_address TEXT NOT NULL CHECK (wallet_address = lower(wallet_address)),
  stat_date      DATE NOT NULL,
  trade_count    BIGINT NOT NULL DEFAULT 0,
  win_count      BIGINT NOT NULL DEFAULT 0,
  realized_pnl   NUMERIC(30,12) NOT NULL DEFAULT 0,
  volume         NUMERIC(30,12) NOT NULL DEFAULT 0,
  long_count     BIGINT NOT NULL DEFAULT 0,
  short_count    BIGINT NOT NULL DEFAULT 0,
  last_trade_at  TIMESTAMPTZ NULL,
  updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (venue_id, market, wallet_address, stat_date),
  FOREIGN KEY (venue_id, wallet_address)
    REFERENCES trader_registry (venue_id, wallet_address) ON DELETE CASCADE
);

-- Range scan for market wallets (index-only: all aggregated columns included).
CREATE INDEX IF NOT EXISTS idx_market_daily_market_date
  ON trader_market_daily_stats (venue_id, market, stat_date)
  INCLUDE (wallet_address, trade_count, win_count, realized_pnl, volume, long_count, short_count, last_trade_at);

-- Retention cleanup by date.
CREATE INDEX IF NOT EXISTS idx_market_daily_date
  ON trader_market_daily_stats (stat_date);

-- Snapshot/coverage full-scan removal.
CREATE INDEX IF NOT EXISTS idx_trader_positions_venue_coin
  ON trader_positions (venue_id, coin)
  INCLUDE (side, position_value, unrealized_pnl, margin_used, leverage, updated_at);

-- Backfill from existing durable trades (UTC day).
INSERT INTO trader_market_daily_stats
  (venue_id, market, wallet_address, stat_date, trade_count, win_count,
   realized_pnl, volume, long_count, short_count, last_trade_at, updated_at)
SELECT t.venue_id, t.market, t.wallet_address,
       (t.closed_at AT TIME ZONE 'UTC')::date AS stat_date,
       COUNT(*)::bigint,
       COUNT(*) FILTER (WHERE t.pnl > 0)::bigint,
       COALESCE(SUM(t.pnl), 0),
       COALESCE(SUM(t.volume), 0),
       COUNT(*) FILTER (WHERE t.side = 'LONG')::bigint,
       COUNT(*) FILTER (WHERE t.side = 'SHORT')::bigint,
       MAX(t.closed_at),
       NOW()
FROM trader_trades t
GROUP BY t.venue_id, t.market, t.wallet_address, (t.closed_at AT TIME ZONE 'UTC')::date
ON CONFLICT (venue_id, market, wallet_address, stat_date) DO UPDATE SET
  trade_count   = EXCLUDED.trade_count,
  win_count     = EXCLUDED.win_count,
  realized_pnl  = EXCLUDED.realized_pnl,
  volume        = EXCLUDED.volume,
  long_count    = EXCLUDED.long_count,
  short_count   = EXCLUDED.short_count,
  last_trade_at = EXCLUDED.last_trade_at,
  updated_at    = NOW();
