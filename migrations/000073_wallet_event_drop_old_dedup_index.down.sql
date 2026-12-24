-- 000073 down: recreate the old (dedup_key, occurred_at) unique constraint.

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conname = 'trader_wallet_event_dedup_key_occurred_at_key'
    ) THEN
        ALTER TABLE trader_wallet_event
            ADD CONSTRAINT trader_wallet_event_dedup_key_occurred_at_key
            UNIQUE (dedup_key, occurred_at);
    END IF;
END $$;
