ALTER TABLE copy_signals
    DROP COLUMN IF EXISTS trader_start_position,
    DROP COLUMN IF EXISTS trader_fill_size;
