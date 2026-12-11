-- Copy Trade v2 manual queue audit (D5).
ALTER TABLE copy_signals
    ADD COLUMN IF NOT EXISTS action_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS action_at TIMESTAMPTZ NULL;
