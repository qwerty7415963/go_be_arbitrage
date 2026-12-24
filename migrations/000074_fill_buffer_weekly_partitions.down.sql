-- 000074 down: restore the monthly partitioned table shape by swapping back
-- the preserved trader_fill_buffer_old table and dropping the weekly parent.

ALTER TABLE trader_fill_buffer RENAME TO trader_fill_buffer_weekly;
ALTER TABLE trader_fill_buffer_old RENAME TO trader_fill_buffer;
DROP TABLE IF EXISTS trader_fill_buffer_weekly CASCADE;
