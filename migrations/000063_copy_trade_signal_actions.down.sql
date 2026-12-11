ALTER TABLE copy_signals
    DROP COLUMN IF EXISTS action_by,
    DROP COLUMN IF EXISTS action_at;
