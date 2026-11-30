-- Phase 4 metric correctness: source labels and roi widening.
ALTER TABLE trader_period_metrics
    ADD COLUMN IF NOT EXISTS pnl_source TEXT NULL
        CHECK (pnl_source IS NULL OR pnl_source IN ('leaderboard', 'computed'));
ALTER TABLE trader_period_metrics
    ADD COLUMN IF NOT EXISTS roi_source TEXT NULL
        CHECK (roi_source IS NULL OR roi_source IN ('leaderboard', 'fallback'));
ALTER TABLE trader_period_metrics
    ALTER COLUMN roi TYPE NUMERIC(30, 12);