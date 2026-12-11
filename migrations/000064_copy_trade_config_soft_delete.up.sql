-- Copy Trade v2 reset keep_configs=false soft-deletes configs while freeing
-- the (user, venue, wallet) slot for a new config.
ALTER TABLE copy_configs
    ADD COLUMN IF NOT EXISTS deleted_at TIMESTAMPTZ NULL;

ALTER TABLE copy_configs
    DROP CONSTRAINT IF EXISTS copy_configs_user_id_venue_id_wallet_address_key;

CREATE UNIQUE INDEX IF NOT EXISTS uq_copy_configs_active_wallet
    ON copy_configs (user_id, venue_id, wallet_address)
    WHERE deleted_at IS NULL;
