-- Copy Trade v2 expand DOWN. Only for the additive expand step.
-- Refuses (via constraint failure/notice) when v2-only data would be lost.
-- The data cutover (contract-1 + epoch) has its own irreversible step.

DROP TABLE IF EXISTS migration_state;
DROP TABLE IF EXISTS copy_watch_slots;
DROP TABLE IF EXISTS mark_snapshot;
DROP TABLE IF EXISTS fee_schedule;
DROP TABLE IF EXISTS copy_signal_fills;
DROP TABLE IF EXISTS position_contributions;
DROP TABLE IF EXISTS paper_account_resets;

DROP INDEX IF EXISTS uq_copy_signals_oid_group;
DROP INDEX IF EXISTS idx_copy_signals_account_epoch_created;
DROP INDEX IF EXISTS idx_paper_positions_account_epoch_status;
DROP INDEX IF EXISTS idx_paper_fills_account_epoch_created;

ALTER TABLE paper_fills DROP CONSTRAINT IF EXISTS paper_fills_kind_check;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM paper_fills WHERE kind <> 'trade') THEN
        ALTER TABLE paper_fills DROP COLUMN IF EXISTS kind;
    ELSE
        RAISE EXCEPTION 'cannot down: paper_fills contains reset_close rows';
    END IF;
END $$;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM paper_fills WHERE config_id IS NULL OR source_tid IS NULL OR source_wallet IS NULL) THEN
        ALTER TABLE paper_fills ALTER COLUMN config_id SET NOT NULL;
        ALTER TABLE paper_fills ALTER COLUMN source_tid SET NOT NULL;
        ALTER TABLE paper_fills ALTER COLUMN source_wallet SET NOT NULL;
    ELSE
        RAISE NOTICE 'paper_fills has null source rows; leaving columns nullable';
    END IF;
END $$;

ALTER TABLE paper_fills
    DROP COLUMN IF EXISTS epoch,
    DROP COLUMN IF EXISTS trader_price,
    DROP COLUMN IF EXISTS mark,
    DROP COLUMN IF EXISTS price_vs_trader_bps,
    DROP COLUMN IF EXISTS mark_stale,
    DROP COLUMN IF EXISTS price_source;

ALTER TABLE paper_positions
    DROP COLUMN IF EXISTS epoch,
    DROP COLUMN IF EXISTS source_config_id;

ALTER TABLE copy_signals DROP CONSTRAINT IF EXISTS copy_signals_status_check;
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM copy_signals WHERE status = 'CANCELLED_BY_RESET') THEN
        ALTER TABLE copy_signals ADD CONSTRAINT copy_signals_status_check
            CHECK (status IN ('PENDING','EXECUTED','SKIPPED','FAILED','EXPIRED'));
    ELSE
        RAISE NOTICE 'copy_signals has CANCELLED_BY_RESET rows; status constraint left permissive';
    END IF;
END $$;

ALTER TABLE copy_signals
    DROP COLUMN IF EXISTS epoch,
    DROP COLUMN IF EXISTS source_oid,
    DROP COLUMN IF EXISTS group_seq,
    DROP COLUMN IF EXISTS trader_vwap,
    DROP COLUMN IF EXISTS reason_code;

ALTER TABLE copy_configs
    DROP CONSTRAINT IF EXISTS copy_configs_entry_guard_check,
    DROP CONSTRAINT IF EXISTS copy_configs_group_window_check,
    DROP CONSTRAINT IF EXISTS copy_configs_source_state_check,
    DROP CONSTRAINT IF EXISTS copy_configs_max_notional_check;

ALTER TABLE copy_configs
    DROP COLUMN IF EXISTS entry_guard,
    DROP COLUMN IF EXISTS existing_positions_mode,
    DROP COLUMN IF EXISTS group_window_ms,
    DROP COLUMN IF EXISTS max_notional_per_signal,
    DROP COLUMN IF EXISTS max_notional_per_position,
    DROP COLUMN IF EXISTS over_capacity,
    DROP COLUMN IF EXISTS winding_down,
    DROP COLUMN IF EXISTS source_state;

ALTER TABLE paper_accounts DROP COLUMN IF EXISTS current_epoch;
