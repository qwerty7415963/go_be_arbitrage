//go:build integration

package data

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/abi"
)

func TestRepo_OrderFlowFundingAndCoverage(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}
	pool := integrationPool(t)
	venueID := seedVenue(t, pool)
	repo := NewRepository(pool)
	ctx := context.Background()
	base := time.Date(2023, 11, 14, 0, 0, 0, 0, time.UTC)

	var instrumentID uuid.UUID
	code := fmt.Sprintf("SBOTP2-%d", time.Now().UnixNano())
	if err := pool.QueryRow(ctx, `
		INSERT INTO instruments (canonical_symbol, base_asset, quote_asset, instrument_type, price_tick, quantity_step)
		VALUES ($1, 'BTC', 'USDT', 'PERP', '0.1', '0.001') RETURNING id`, code).Scan(&instrumentID); err != nil {
		t.Fatalf("seed instrument: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO venue_instruments (venue_id, instrument_id, venue_symbol) VALUES ($1, $2, 'BTCUSDT')`, venueID, instrumentID); err != nil {
		t.Fatalf("seed venue_instruments: %v", err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = pool.Exec(bg, `DELETE FROM funding_rates WHERE venue_id = $1`, venueID)
		_, _ = pool.Exec(bg, `DELETE FROM venue_instruments WHERE venue_id = $1`, venueID)
		_, _ = pool.Exec(bg, `DELETE FROM instruments WHERE id = $1`, instrumentID)
		_, _ = pool.Exec(bg, `DELETE FROM ob_snapshots WHERE venue_id = $1`, venueID)
		_, _ = pool.Exec(bg, `DELETE FROM trade_tape WHERE venue_id = $1`, venueID)
	})

	if _, err := repo.Upsert(ctx, []OHLCV{{VenueID: venueID, Symbol: "BTCUSDT", Timeframe: "1h", TS: base, O: 100, H: 101, L: 99, C: 100.5, V: 10}}); err != nil {
		t.Fatalf("seed ohlcv: %v", err)
	}
	snap := &BookSnapshotRecord{
		VenueID: venueID, Symbol: "BTCUSDT", TS: base,
		Bids: []BookLevel{{Price: 100, Qty: 1}, {Price: 99, Qty: 2}},
		Asks: []BookLevel{{Price: 101, Qty: 1}, {Price: 102, Qty: 2}},
	}
	if err := repo.UpsertBookSnapshot(ctx, snap); err != nil {
		t.Fatalf("UpsertBookSnapshot: %v", err)
	}
	gotBook, err := repo.LatestBookAt(ctx, venueID, "BTCUSDT", base.Add(time.Second))
	if err != nil || gotBook == nil || len(gotBook.Bids) != 2 || gotBook.Bids[0].Price != 100 || gotBook.Asks[1].Qty != 2 {
		t.Fatalf("LatestBookAt=%+v err=%v", gotBook, err)
	}
	if none, err := repo.LatestBookAt(ctx, venueID, "BTCUSDT", base.Add(-time.Second)); err != nil || none != nil {
		t.Fatalf("book before first snapshot should be nil: %+v err=%v", none, err)
	}
	books, err := repo.ListBookSnapshotsRange(ctx, venueID, "BTCUSDT", base, base.Add(time.Second), 10)
	if err != nil || len(books) != 1 {
		t.Fatalf("ListBookSnapshotsRange len=%d err=%v", len(books), err)
	}

	trades := []TapeTrade{
		{VenueID: venueID, Symbol: "BTCUSDT", TS: base, Price: 100.5, Qty: 0.5, Side: "buy", Aggressor: true},
		{VenueID: venueID, Symbol: "BTCUSDT", TS: base.Add(time.Second), Price: 100.25, Qty: 0.25, Side: "sell", Aggressor: false},
	}
	if n, err := repo.UpsertTape(ctx, trades); err != nil || n != 2 {
		t.Fatalf("UpsertTape n=%d err=%v", n, err)
	}
	rows, err := repo.ListTapeRange(ctx, venueID, "BTCUSDT", base, base.Add(time.Second), 10)
	if err != nil || len(rows) != 2 || rows[0].Side != "buy" || !rows[0].Aggressor || rows[1].Side != "sell" || rows[1].Aggressor {
		t.Fatalf("ListTapeRange=%+v err=%v", rows, err)
	}

	if _, err := pool.Exec(ctx, `
		INSERT INTO funding_rates (venue_id, instrument_id, observed_at, funding_rate, interval_seconds, mark_price, open_interest)
		VALUES ($1, $2, $3, '0.0001', 28800, '100.5', '999.5')`, venueID, instrumentID, base); err != nil {
		t.Fatalf("seed funding: %v", err)
	}
	funding, err := repo.LatestFundingAt(ctx, venueID, instrumentID, base.Add(time.Minute))
	if err != nil || funding == nil || funding.FundingRate != 0.0001 || funding.MarkPrice != 100.5 || funding.OpenInterest != 999.5 {
		t.Fatalf("LatestFundingAt=%+v err=%v", funding, err)
	}
	if none, err := repo.LatestFundingAt(ctx, venueID, instrumentID, base.Add(-time.Minute)); err != nil || none != nil {
		t.Fatalf("funding before first row should be nil: %+v err=%v", none, err)
	}

	provider := &MarketDataProvider{Repo: repo, VenueID: venueID, InstrumentID: instrumentID}
	provBook := provider.Book("BTCUSDT", base.UnixMilli())
	if provBook == nil || len(provBook.Bids) != 2 || provBook.Bids[0].Price != 100 {
		t.Fatalf("provider.Book=%+v", provBook)
	}
	provTape := provider.Tape("BTCUSDT", base.UnixMilli(), base.Add(time.Second).UnixMilli())
	if len(provTape) != 2 || provTape[0].Side != abi.TapeSideBuy || provTape[0].Aggressor != abi.TapeAggressorActive || provTape[0].TS != base.UnixMilli() {
		t.Fatalf("provider.Tape=%+v", provTape)
	}
	if got := provider.FundingRate("BTCUSDT", "1h", base.Add(time.Minute).UnixMilli()); got != 0.0001 {
		t.Fatalf("provider.FundingRate=%v", got)
	}
	if got := provider.OpenInterest("BTCUSDT", base.Add(time.Minute).UnixMilli()); got != 999.5 {
		t.Fatalf("provider.OpenInterest=%v", got)
	}
	if got := provider.MarkPrice("BTCUSDT", base.Add(time.Minute).UnixMilli()); got != 100.5 {
		t.Fatalf("provider.MarkPrice=%v", got)
	}
	if got := provider.FundingRate("BTCUSDT", "1h", base.Add(-time.Minute).UnixMilli()); got != 0 {
		t.Fatalf("provider future leak: FundingRate=%v", got)
	}

	cov, err := repo.Coverage(ctx, &venueID)
	if err != nil || len(cov) != 1 {
		t.Fatalf("Coverage=%+v err=%v", cov, err)
	}
	if !cov[0].OrderFlow || !cov[0].Derivatives || cov[0].Snapshots != 1 || cov[0].Tapes != 2 {
		t.Fatalf("coverage P2 flags wrong: %+v", cov[0])
	}

	snaps, tapes, err := repo.DeleteOldOrderFlow(ctx, base.Add(time.Second))
	if err != nil || snaps != 1 || tapes != 1 {
		t.Fatalf("DeleteOldOrderFlow snaps=%d tapes=%d err=%v", snaps, tapes, err)
	}
	remaining, err := repo.ListTapeRange(ctx, venueID, "BTCUSDT", base, base.Add(time.Second), 10)
	if err != nil || len(remaining) != 1 || remaining[0].Side != "sell" {
		t.Fatalf("remaining tape=%+v err=%v", remaining, err)
	}
}
