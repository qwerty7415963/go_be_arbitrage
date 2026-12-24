-- 000072: create expression unique index on trader_wallet_event (dedup hash)
-- D5: unique on ((md5(dedup_key)), occurred_at). Old (dedup_key, occurred_at)
-- unique index/constraint is kept in place; dropped only by 000073.
--
-- Transactional CREATE UNIQUE INDEX (golang-migrate runs in a tx, so
-- CONCURRENTLY is not available). Lock window: brief exclusive lock on the
-- partitioned parent while each partition is indexed; build may take time on
-- large partitions. Run in a low-traffic/maintenance window if needed.

CREATE UNIQUE INDEX IF NOT EXISTS trader_wallet_event_dedup_hash_uidx
    ON trader_wallet_event ((md5(dedup_key)), occurred_at);
