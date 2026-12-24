-- 000073: drop the old (dedup_key, occurred_at) unique constraint/index on
-- trader_wallet_event after the BE has switched to the expression conflict
-- target (000072). Proof-gated by integration/duplicate tests.
--
-- Transactional drop (low-traffic window acceptable).

ALTER TABLE trader_wallet_event
    DROP CONSTRAINT IF EXISTS trader_wallet_event_dedup_key_occurred_at_key;

DROP INDEX IF EXISTS trader_wallet_event_dedup_key_occurred_at_key;
