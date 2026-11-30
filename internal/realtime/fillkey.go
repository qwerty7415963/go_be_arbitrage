package realtime

import (
	"fmt"
	"time"

	"github.com/google/uuid"
)

// FillKey builds the canonical fill identity:
// venue_id | wallet_address | coin | tid | trade_time_ms
func FillKey(venueID uuid.UUID, wallet, coin string, tid int64, tradeTime time.Time) string {
	return fmt.Sprintf("%s|%s|%s|%d|%d", venueID.String(), wallet, coin, tid, tradeTime.UTC().UnixMilli())
}

// FillKeyString is a variant accepting a venue id string.
func FillKeyString(venueID, wallet, coin string, tid int64, tradeTime time.Time) string {
	return fmt.Sprintf("%s|%s|%s|%d|%d", venueID, wallet, coin, tid, tradeTime.UTC().UnixMilli())
}
