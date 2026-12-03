-- Group alias data is irreversible; only the column is restored.
ALTER TABLE trader_bucket_members DROP COLUMN IF EXISTS data_status;
ALTER TABLE trader_group_members ADD COLUMN IF NOT EXISTS alias TEXT NULL;
