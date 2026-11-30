package notify

import (
	"context"
	"database/sql"
	"time"

	"github.com/google/uuid"
)

// NotifyFillCursor mirrors notify_fill_cursor.
type NotifyFillCursor struct {
	VenueID       uuid.UUID
	WalletAddress string
	LastTradeTime *time.Time
	LastCoin      *string
	LastTid       *int64
	UpdatedAt     time.Time
}

// GetNotifyFillCursor loads a cursor if present.
func (r *Repository) GetNotifyFillCursor(ctx context.Context, venueID uuid.UUID, wallet string) (*NotifyFillCursor, error) {
	if r == nil || r.pool == nil {
		return nil, nil
	}
	row := r.pool.QueryRow(ctx, `
		SELECT venue_id, wallet_address, last_trade_time, last_coin, last_tid, updated_at
		FROM notify_fill_cursor WHERE venue_id=$1 AND wallet_address=$2`, venueID, wallet)
	var c NotifyFillCursor
	var lastTrade sql.NullTime
	var lastCoin sql.NullString
	var lastTid sql.NullInt64
	if err := row.Scan(&c.VenueID, &c.WalletAddress, &lastTrade, &lastCoin, &lastTid, &c.UpdatedAt); err != nil {
		// not found
		return nil, nil
	}
	if lastTrade.Valid {
		t := lastTrade.Time
		c.LastTradeTime = &t
	}
	if lastCoin.Valid {
		s := lastCoin.String
		c.LastCoin = &s
	}
	if lastTid.Valid {
		v := lastTid.Int64
		c.LastTid = &v
	}
	return &c, nil
}

// UpsertNotifyFillCursor inserts or updates cursor.
func (r *Repository) UpsertNotifyFillCursor(ctx context.Context, c *NotifyFillCursor) error {
	if r == nil || r.pool == nil || c == nil {
		return nil
	}
	_, err := r.pool.Exec(ctx, `
		INSERT INTO notify_fill_cursor (venue_id, wallet_address, last_trade_time, last_coin, last_tid, updated_at)
		VALUES ($1,$2,$3,$4,$5,NOW())
		ON CONFLICT (venue_id, wallet_address) DO UPDATE SET
			last_trade_time=EXCLUDED.last_trade_time,
			last_coin=EXCLUDED.last_coin,
			last_tid=EXCLUDED.last_tid,
			updated_at=NOW()`, c.VenueID, c.WalletAddress, c.LastTradeTime, c.LastCoin, c.LastTid)
	return err
}
