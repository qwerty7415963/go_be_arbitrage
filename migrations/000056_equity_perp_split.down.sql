ALTER TABLE trader_equity_intraday
    DROP COLUMN IF EXISTS account_value_perp;

ALTER TABLE trader_equity_daily
    DROP COLUMN IF EXISTS daily_return_perp,
    DROP COLUMN IF EXISTS peak_equity_perp,
    DROP COLUMN IF EXISTS end_equity_perp,
    DROP COLUMN IF EXISTS start_equity_perp;
