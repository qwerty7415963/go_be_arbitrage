-- Following and group membership are unified: backfill a follow for every
-- existing membership that has none. Idempotent.
INSERT INTO trader_follows (user_id, venue_id, wallet_address, notify_enabled, created_at, updated_at)
SELECT g.user_id, m.venue_id, m.wallet_address, TRUE, MIN(m.added_at), NOW()
FROM trader_group_members m
JOIN trader_groups g ON g.id = m.group_id
GROUP BY g.user_id, m.venue_id, m.wallet_address
ON CONFLICT (user_id, venue_id, wallet_address) DO NOTHING;
