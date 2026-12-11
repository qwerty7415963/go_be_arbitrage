ALTER TABLE paper_accounts
    DROP CONSTRAINT IF EXISTS paper_accounts_paused_by_check,
    DROP CONSTRAINT IF EXISTS paper_accounts_risk_pct_check,
    DROP CONSTRAINT IF EXISTS paper_accounts_max_positions_check;

ALTER TABLE paper_accounts
    DROP COLUMN IF EXISTS risk_enabled,
    DROP COLUMN IF EXISTS max_exposure_pct,
    DROP COLUMN IF EXISTS max_coin_notional_pct,
    DROP COLUMN IF EXISTS max_open_positions,
    DROP COLUMN IF EXISTS daily_loss_pct,
    DROP COLUMN IF EXISTS drawdown_pct,
    DROP COLUMN IF EXISTS paused_by,
    DROP COLUMN IF EXISTS paused_at,
    DROP COLUMN IF EXISTS day_start_equity,
    DROP COLUMN IF EXISTS day_key,
    DROP COLUMN IF EXISTS peak_equity;
