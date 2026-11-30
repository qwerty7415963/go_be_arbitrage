-- Down migration for phase 4 metric sources.
-- Values above NUMERIC(20,12) cannot be restored; migration may fail in that case.
ALTER TABLE trader_period_metrics
    ALTER COLUMN roi TYPE NUMERIC(20, 12);
ALTER TABLE trader_period_metrics
    DROP COLUMN IF EXISTS roi_source;
ALTER TABLE trader_period_metrics
    DROP COLUMN IF EXISTS pnl_source;