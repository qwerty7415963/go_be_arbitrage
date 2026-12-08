-- Perps and combined (spot+perp) equity are stored separately so perps-only
-- surfaces (groups/follows/overview) do not mix in spot value.
ALTER TABLE trader_equity_daily
    ADD COLUMN IF NOT EXISTS start_equity_perp NUMERIC(30, 12) NULL,
    ADD COLUMN IF NOT EXISTS end_equity_perp NUMERIC(30, 12) NULL,
    ADD COLUMN IF NOT EXISTS peak_equity_perp NUMERIC(30, 12) NULL,
    ADD COLUMN IF NOT EXISTS daily_return_perp NUMERIC(30, 12) NULL;

ALTER TABLE trader_equity_intraday
    ADD COLUMN IF NOT EXISTS account_value_perp NUMERIC(30, 12) NULL;
