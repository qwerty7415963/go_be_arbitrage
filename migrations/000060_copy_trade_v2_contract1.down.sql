-- Down for contract-1. Fails if duplicate (account_id, coin, side) rows exist;
-- export epoch-2 data first in that case (contract v2 §9.3).

DROP INDEX IF EXISTS uq_paper_positions_open;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'paper_positions_account_id_coin_side_key') THEN
        ALTER TABLE paper_positions
            ADD CONSTRAINT paper_positions_account_id_coin_side_key UNIQUE (account_id, coin, side);
    END IF;
END $$;
