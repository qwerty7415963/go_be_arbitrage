-- 000072 down: drop the expression unique index, leaving the old dedup
-- (dedup_key, occurred_at) unique constraint untouched.

DROP INDEX IF EXISTS trader_wallet_event_dedup_hash_uidx;
