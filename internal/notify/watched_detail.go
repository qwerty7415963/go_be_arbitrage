package notify

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/google/uuid"
)

// WatchedWalletDetail is a richer notify-watched wallet record (contract Phase 3).
type WatchedWalletDetail struct {
	VenueID         uuid.UUID
	WalletAddress   string
	HasGroupAlert   bool
	FollowCreatedAt *time.Time
	GroupAddedAt    *time.Time
}

// WatchedWalletDetails returns notify-watched wallets with relationship timestamps.
func (r *Repository) WatchedWalletDetails(ctx context.Context) ([]WatchedWalletDetail, error) {
	if r == nil || r.pool == nil {
		return nil, nil
	}
	rows, err := r.pool.Query(ctx, `
		WITH group_rows AS (
			SELECT m.venue_id, m.wallet_address, MIN(m.added_at) AS added_at,
			       BOOL_OR(g.notify_enabled) AS group_notify,
			       BOOL_OR(EXISTS (
			         SELECT 1 FROM group_alerts ga
			         WHERE ga.group_id = m.group_id AND ga.enabled = TRUE AND ga.notify_telegram = TRUE
			       )) AS has_alert
			FROM trader_group_members m
			JOIN trader_groups g ON g.id = m.group_id
			JOIN telegram_bindings b ON b.user_id = g.user_id AND b.status = 'active'
			LEFT JOIN trader_follows f ON f.user_id = g.user_id AND f.venue_id = m.venue_id AND f.wallet_address = m.wallet_address
			WHERE g.notify_enabled = TRUE
			  AND COALESCE(f.notify_enabled, TRUE) = TRUE
			GROUP BY m.venue_id, m.wallet_address
		),
		follow_rows AS (
			SELECT f.venue_id, f.wallet_address, MIN(f.created_at) AS created_at
			FROM trader_follows f
			JOIN telegram_bindings b ON b.user_id = f.user_id AND b.status = 'active'
			WHERE f.notify_enabled = TRUE
			GROUP BY f.venue_id, f.wallet_address
		)
		SELECT COALESCE(g.venue_id, f.venue_id) AS venue_id,
		       COALESCE(g.wallet_address, f.wallet_address) AS wallet_address,
		       COALESCE(g.has_alert, FALSE) AS has_alert,
		       f.created_at AS follow_created_at,
		       g.added_at AS group_added_at
		FROM group_rows g
		FULL OUTER JOIN follow_rows f
		  ON f.venue_id = g.venue_id AND f.wallet_address = g.wallet_address
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WatchedWalletDetail{}
	for rows.Next() {
		var d WatchedWalletDetail
		var follow, group sql.NullTime
		// need sql import; use interface scan
		var venue uuid.UUID
		var wallet string
		var has bool
		if err := rows.Scan(&venue, &wallet, &has, &follow, &group); err != nil {
			return nil, err
		}
		d.VenueID = venue
		d.WalletAddress = strings.ToLower(strings.TrimSpace(wallet))
		d.HasGroupAlert = has
		if follow.Valid {
			t := follow.Time
			d.FollowCreatedAt = &t
		}
		if group.Valid {
			t := group.Time
			d.GroupAddedAt = &t
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
