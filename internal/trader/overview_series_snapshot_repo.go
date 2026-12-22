package trader

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// OverviewSeriesSnapshot is a precomputed overview series payload row.
type OverviewSeriesSnapshot struct {
	VenueID    uuid.UUID
	ComputedAt time.Time
	Payload    []byte
}

// GetOverviewSeriesSnapshot loads the overview series snapshot row (nil, nil when absent).
func (r *Repository) GetOverviewSeriesSnapshot(ctx context.Context, venueID uuid.UUID) (*OverviewSeriesSnapshot, error) {
	var s OverviewSeriesSnapshot
	err := r.pool.QueryRow(ctx, `
		SELECT venue_id, computed_at, payload
		FROM trader_overview_series_snapshots
		WHERE venue_id = $1`, venueID).Scan(&s.VenueID, &s.ComputedAt, &s.Payload)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &s, nil
}

// UpsertOverviewSeriesSnapshot stores/updates the overview series snapshot row.
func (r *Repository) UpsertOverviewSeriesSnapshot(ctx context.Context, venueID uuid.UUID, payload []byte, computedAt time.Time) error {
	_, err := r.pool.Exec(ctx, `
		INSERT INTO trader_overview_series_snapshots (venue_id, computed_at, payload)
		VALUES ($1, $2, $3)
		ON CONFLICT (venue_id) DO UPDATE SET
			computed_at = EXCLUDED.computed_at,
			payload = EXCLUDED.payload`,
		venueID, computedAt, payload)
	return err
}
