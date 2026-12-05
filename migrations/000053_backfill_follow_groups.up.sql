-- Backfill pre-existing data for the "follow belongs to a group" invariant.
-- Contracts run before this feature allowed independent follows (no group).
-- This migration enforces: (1) any user with follows has >=1 group, and
-- (2) every follow that is in none of the user's groups is attached to the
-- user's earliest-created group. Idempotent.

-- (1) Users who have follows but no group get a default "Main" group.
INSERT INTO trader_groups (user_id, name, description)
SELECT DISTINCT f.user_id, 'Main', ''
FROM trader_follows f
WHERE NOT EXISTS (
    SELECT 1 FROM trader_groups g WHERE g.user_id = f.user_id
);

-- (2) Attach each follow that is in none of the user's groups to the
--     user's earliest-created group.
INSERT INTO trader_group_members (group_id, venue_id, wallet_address, added_at, updated_at)
SELECT dg.id, f.venue_id, f.wallet_address, NOW(), NOW()
FROM trader_follows f
JOIN LATERAL (
    SELECT g.id
    FROM trader_groups g
    WHERE g.user_id = f.user_id
    ORDER BY g.created_at ASC, g.id ASC
    LIMIT 1
) AS dg ON TRUE
WHERE NOT EXISTS (
    SELECT 1
    FROM trader_group_members m
    JOIN trader_groups g2 ON g2.id = m.group_id
    WHERE g2.user_id = f.user_id
      AND m.venue_id = f.venue_id
      AND m.wallet_address = f.wallet_address
)
ON CONFLICT (group_id, venue_id, wallet_address) DO NOTHING;
