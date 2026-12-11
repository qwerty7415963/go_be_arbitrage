-- Copy Trade v2 contract-1: per-epoch open-position uniqueness.
-- Replaces the v1 (account_id, coin, side) unique with a partial unique on
-- open rows only, so closed history can coexist across epochs.

ALTER TABLE paper_positions
    DROP CONSTRAINT IF EXISTS paper_positions_account_id_coin_side_key;

CREATE UNIQUE INDEX IF NOT EXISTS uq_paper_positions_open
    ON paper_positions (account_id, epoch, coin, side)
    WHERE status = 'OPEN';
