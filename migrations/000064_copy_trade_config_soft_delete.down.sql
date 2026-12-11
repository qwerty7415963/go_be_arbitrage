DROP INDEX IF EXISTS uq_copy_configs_active_wallet;

ALTER TABLE copy_configs
    ADD CONSTRAINT copy_configs_user_id_venue_id_wallet_address_key
    UNIQUE (user_id, venue_id, wallet_address);

ALTER TABLE copy_configs
    DROP COLUMN IF EXISTS deleted_at;
