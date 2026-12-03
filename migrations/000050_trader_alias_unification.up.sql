-- Group aliases are removed; trader_follows.alias is the single user alias.
ALTER TABLE trader_group_members DROP COLUMN IF EXISTS alias;

-- Bucket wallet rows expose the wallet's period data-status for the scanner-style dot.
ALTER TABLE trader_bucket_members
    ADD COLUMN IF NOT EXISTS data_status TEXT NULL
    CHECK (data_status IS NULL OR data_status IN ('ready', 'stale', 'error', 'syncing'));
