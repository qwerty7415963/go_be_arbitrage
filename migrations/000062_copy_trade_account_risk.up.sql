-- Copy Trade v2 account-level risk limits (D8).
-- Existing accounts start disabled with null limits; new accounts created while
-- copy trade is enabled receive the contract defaults in application code.

ALTER TABLE paper_accounts
    ADD COLUMN IF NOT EXISTS risk_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS max_exposure_pct NUMERIC(8,4) NULL,
    ADD COLUMN IF NOT EXISTS max_coin_notional_pct NUMERIC(8,4) NULL,
    ADD COLUMN IF NOT EXISTS max_open_positions INT NULL,
    ADD COLUMN IF NOT EXISTS daily_loss_pct NUMERIC(8,4) NULL,
    ADD COLUMN IF NOT EXISTS drawdown_pct NUMERIC(8,4) NULL,
    ADD COLUMN IF NOT EXISTS paused_by TEXT NULL,
    ADD COLUMN IF NOT EXISTS paused_at TIMESTAMPTZ NULL,
    ADD COLUMN IF NOT EXISTS day_start_equity NUMERIC(30,12) NULL,
    ADD COLUMN IF NOT EXISTS day_key TEXT NULL,
    ADD COLUMN IF NOT EXISTS peak_equity NUMERIC(30,12) NULL;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'paper_accounts_paused_by_check') THEN
        ALTER TABLE paper_accounts ADD CONSTRAINT paper_accounts_paused_by_check
            CHECK (paused_by IS NULL OR paused_by IN ('manual','daily_loss','drawdown'));
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'paper_accounts_risk_pct_check') THEN
        ALTER TABLE paper_accounts ADD CONSTRAINT paper_accounts_risk_pct_check
            CHECK (
                (max_exposure_pct IS NULL OR max_exposure_pct > 0) AND
                (max_coin_notional_pct IS NULL OR max_coin_notional_pct > 0) AND
                (daily_loss_pct IS NULL OR daily_loss_pct > 0) AND
                (drawdown_pct IS NULL OR drawdown_pct > 0)
            );
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'paper_accounts_max_positions_check') THEN
        ALTER TABLE paper_accounts ADD CONSTRAINT paper_accounts_max_positions_check
            CHECK (max_open_positions IS NULL OR max_open_positions > 0);
    END IF;
END $$;
