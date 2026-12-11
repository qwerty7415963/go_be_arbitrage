-- Copy Trade v2: persist the trader's position baseline for N5 proportional close.
ALTER TABLE copy_signals
    ADD COLUMN IF NOT EXISTS trader_start_position NUMERIC(30,12) NULL,
    ADD COLUMN IF NOT EXISTS trader_fill_size NUMERIC(30,12) NULL;
