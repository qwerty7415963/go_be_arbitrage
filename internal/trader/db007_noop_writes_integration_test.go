//go:build integration

package trader

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DB-007: skipped no-op hot-path writes. A repeated write with identical data
// must not rewrite the row (xmin and the row version timestamp stay the same);
// changed data must update the row.

func db007ReadVersion(t *testing.T, pool *pgxpool.Pool, query string, args ...any) (string, time.Time) {
	t.Helper()
	var xmin string
	var ts time.Time
	if err := pool.QueryRow(context.Background(), query, args...).Scan(&xmin, &ts); err != nil {
		t.Fatalf("read row version: %v", err)
	}
	return xmin, ts
}

func db007TradesVersion(t *testing.T, pool *pgxpool.Pool, venueID uuid.UUID, addr, market string, openedAt, closedAt time.Time) (string, time.Time) {
	t.Helper()
	return db007ReadVersion(t, pool, `
		SELECT xmin::text, updated_at FROM trader_trades
		WHERE venue_id = $1 AND wallet_address = $2
		  AND market = $3 AND opened_at = $4 AND closed_at = $5`,
		venueID, addr, market, openedAt, closedAt)
}

func db007SummaryVersion(t *testing.T, pool *pgxpool.Pool, venueID uuid.UUID, addr string) (string, time.Time) {
	t.Helper()
	return db007ReadVersion(t, pool, `
		SELECT xmin::text, updated_at FROM trader_position_summary
		WHERE venue_id = $1 AND wallet_address = $2`,
		venueID, addr)
}

func db007WalletStateVersion(t *testing.T, pool *pgxpool.Pool, venueID uuid.UUID, addr, coin string) (string, time.Time) {
	t.Helper()
	return db007ReadVersion(t, pool, `
		SELECT xmin::text, updated_at FROM trader_wallet_event_state
		WHERE venue_id = $1 AND wallet_address = $2 AND coin = $3`,
		venueID, addr, coin)
}

func db007Count(t *testing.T, pool *pgxpool.Pool, query string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	return n
}

func db007PosSnap(asOf time.Time, accountValue, ntlPos, marginUsed float64) *PositionSnapshot {
	return &PositionSnapshot{
		Positions: []Position{
			{Coin: "BTC", Side: "LONG", Size: 0.5, EntryPrice: fptr(60000), MarkPrice: fptr(63000)},
			{Coin: "ETH", Side: "SHORT", Size: 2, EntryPrice: fptr(3000), MarkPrice: fptr(2900)},
		},
		AccountValue:    fptr(accountValue),
		TotalNtlPos:     fptr(ntlPos),
		TotalMarginUsed: fptr(marginUsed),
		AsOf:            asOf,
	}
}

// DB-007-01: ReplacePositions with an identical snapshot must not rewrite the
// trader_position_summary row (xmin + updated_at unchanged).
func TestRepo_ReplacePositions_Idempotent_NoRowVersionChange(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	venueID := testVenue(t, pool)
	addr := testAddr()
	cleanupAddrs(t, pool, venueID, addr)
	if _, _, err := repo.UpsertRegistry(ctx, venueID, addr, SourceLeaderboard, nil, nil); err != nil {
		t.Fatalf("registry: %v", err)
	}

	asOf := time.Date(2026, 10, 12, 8, 0, 0, 0, time.UTC)
	snap := db007PosSnap(asOf, 10000, 5000, 800)
	if err := repo.ReplacePositions(ctx, venueID, addr, snap); err != nil {
		t.Fatalf("replace 1: %v", err)
	}
	xmin1, ts1 := db007SummaryVersion(t, pool, venueID, addr)

	if err := repo.ReplacePositions(ctx, venueID, addr, db007PosSnap(asOf, 10000, 5000, 800)); err != nil {
		t.Fatalf("replace 2: %v", err)
	}
	xmin2, ts2 := db007SummaryVersion(t, pool, venueID, addr)
	if xmin2 != xmin1 {
		t.Errorf("summary rewritten on identical snapshot: xmin %s -> %s", xmin1, xmin2)
	}
	if !ts2.Equal(ts1) {
		t.Errorf("summary updated_at moved on identical snapshot: %v -> %v", ts1, ts2)
	}

	// Data still intact.
	sum, err := repo.GetPositionSummary(ctx, venueID, addr)
	if err != nil || sum == nil {
		t.Fatalf("summary: %v %+v", err, sum)
	}
	if sum.AccountValue == nil || *sum.AccountValue != 10000 || sum.TotalNtlPos == nil || *sum.TotalNtlPos != 5000 {
		t.Errorf("summary values changed: %+v", sum)
	}
	got, err := repo.GetPositions(ctx, venueID, addr)
	if err != nil {
		t.Fatalf("positions: %v", err)
	}
	if len(got) != 2 || got[0].Coin != "BTC" || got[1].Coin != "ETH" {
		t.Errorf("positions changed: %+v", got)
	}
}

// DB-007-02: ReplacePositions with a changed data column (account_value, or
// as_of only) must rewrite the summary row and bump updated_at.
func TestRepo_ReplacePositions_ChangedSnapshot_Updates(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	venueID := testVenue(t, pool)
	addr := testAddr()
	cleanupAddrs(t, pool, venueID, addr)
	if _, _, err := repo.UpsertRegistry(ctx, venueID, addr, SourceLeaderboard, nil, nil); err != nil {
		t.Fatalf("registry: %v", err)
	}

	asOf1 := time.Date(2026, 10, 12, 8, 0, 0, 0, time.UTC)
	if err := repo.ReplacePositions(ctx, venueID, addr, db007PosSnap(asOf1, 10000, 5000, 800)); err != nil {
		t.Fatalf("replace 1: %v", err)
	}
	xmin1, ts1 := db007SummaryVersion(t, pool, venueID, addr)
	time.Sleep(10 * time.Millisecond)

	// Changed account_value must update.
	if err := repo.ReplacePositions(ctx, venueID, addr, db007PosSnap(asOf1, 12500, 5000, 800)); err != nil {
		t.Fatalf("replace 2: %v", err)
	}
	xmin2, ts2 := db007SummaryVersion(t, pool, venueID, addr)
	if xmin2 == xmin1 {
		t.Error("summary not rewritten after account_value change (same xmin)")
	}
	if !ts2.After(ts1) {
		t.Errorf("summary updated_at not bumped: %v -> %v", ts1, ts2)
	}
	sum, err := repo.GetPositionSummary(ctx, venueID, addr)
	if err != nil || sum == nil || sum.AccountValue == nil || *sum.AccountValue != 12500 {
		t.Fatalf("summary not updated: %v %+v", err, sum)
	}
	time.Sleep(10 * time.Millisecond)

	// as_of-only change must update (as_of is part of the guarded data cols).
	asOf2 := asOf1.Add(5 * time.Minute)
	if err := repo.ReplacePositions(ctx, venueID, addr, db007PosSnap(asOf2, 12500, 5000, 800)); err != nil {
		t.Fatalf("replace 3: %v", err)
	}
	xmin3, ts3 := db007SummaryVersion(t, pool, venueID, addr)
	if xmin3 == xmin2 {
		t.Error("summary not rewritten after as_of-only change (same xmin)")
	}
	if !ts3.After(ts2) {
		t.Errorf("summary updated_at not bumped on as_of change: %v -> %v", ts2, ts3)
	}
	sum, err = repo.GetPositionSummary(ctx, venueID, addr)
	if err != nil || sum == nil || !sum.AsOf.Equal(asOf2) {
		t.Fatalf("summary as_of not updated: %v %+v", err, sum)
	}
}

// DB-007-03: UpdateWalletEventState (and updateWalletEventStateQ) with an
// identical state must not rewrite the trader_wallet_event_state row; changed
// state must bump updated_at.
func TestRepo_UpdateWalletEventState_Idempotent(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	venueID := testVenue(t, pool)
	addr := testAddr()
	cleanupAddrs(t, pool, venueID, addr)
	if _, _, err := repo.UpsertRegistry(ctx, venueID, addr, SourceLeaderboard, nil, nil); err != nil {
		t.Fatalf("registry: %v", err)
	}

	lastAt := time.Date(2026, 10, 12, 8, 0, 0, 0, time.UTC)
	lastTid := int64(42)
	st := &WalletEventState{
		VenueID: venueID, WalletAddress: addr, Coin: "BTC",
		NetPosition: 1.5, LastFilledAt: &lastAt, LastFilledTID: &lastTid,
	}
	if err := repo.UpdateWalletEventState(ctx, st); err != nil {
		t.Fatalf("update 1: %v", err)
	}
	xmin1, ts1 := db007WalletStateVersion(t, pool, venueID, addr, "BTC")

	if err := repo.UpdateWalletEventState(ctx, st); err != nil {
		t.Fatalf("update 2: %v", err)
	}
	xmin2, ts2 := db007WalletStateVersion(t, pool, venueID, addr, "BTC")
	if xmin2 != xmin1 {
		t.Errorf("wallet state rewritten on identical state: xmin %s -> %s", xmin1, xmin2)
	}
	if !ts2.Equal(ts1) {
		t.Errorf("wallet state updated_at moved on identical state: %v -> %v", ts1, ts2)
	}

	// Same guard must hold for the projectors' transaction-scoped query.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if err := repo.updateWalletEventStateQ(ctx, tx, st); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("updateWalletEventStateQ: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}
	xmin3, ts3 := db007WalletStateVersion(t, pool, venueID, addr, "BTC")
	if xmin3 != xmin1 {
		t.Errorf("wallet state rewritten by updateWalletEventStateQ on identical state: xmin %s -> %s", xmin1, xmin3)
	}
	if !ts3.Equal(ts1) {
		t.Errorf("wallet state updated_at moved by updateWalletEventStateQ: %v -> %v", ts1, ts3)
	}

	// Changed state must rewrite and bump updated_at.
	time.Sleep(10 * time.Millisecond)
	changed := *st
	changed.NetPosition = 2.5
	if err := repo.UpdateWalletEventState(ctx, &changed); err != nil {
		t.Fatalf("update changed: %v", err)
	}
	xmin4, ts4 := db007WalletStateVersion(t, pool, venueID, addr, "BTC")
	if xmin4 == xmin3 {
		t.Error("wallet state not rewritten after net_position change (same xmin)")
	}
	if !ts4.After(ts3) {
		t.Errorf("wallet state updated_at not bumped: %v -> %v", ts3, ts4)
	}
	got, err := repo.GetWalletEventState(ctx, venueID, addr, "BTC")
	if err != nil || got == nil || got.NetPosition != 2.5 {
		t.Fatalf("wallet state not updated: %v %+v", err, got)
	}
}

// DB-007-04: ReplaceTradesForDay with the same day list must not rewrite any
// trade row (xmin + updated_at unchanged), while a changed row in the same
// recompute is updated and unchanged rows stay untouched.
func TestRepo_ReplaceTradesForDay_Idempotent_NoRowRewrite(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	venueID := testVenue(t, pool)
	addr := testAddr()
	cleanupAddrs(t, pool, venueID, addr)
	if _, _, err := repo.UpsertRegistry(ctx, venueID, addr, SourceLeaderboard, nil, nil); err != nil {
		t.Fatalf("registry: %v", err)
	}

	day := time.Date(2026, 10, 12, 0, 0, 0, 0, time.UTC)
	openA, closeA := day.Add(1*time.Hour), day.Add(2*time.Hour)
	openB, closeB := day.Add(3*time.Hour), day.Add(4*time.Hour)
	trades := []CompletedTrade{
		{Market: "BTC", Long: true, OpenTime: openA, CloseTime: closeA, Volume: 30000, PnL: 1500, Fees: 30, Fills: 3},
		{Market: "ETH", Long: false, OpenTime: openB, CloseTime: closeB, Volume: 5000, PnL: -100, Fees: 5, Fills: 2},
	}
	if err := repo.ReplaceTradesForDay(ctx, venueID, addr, day, trades); err != nil {
		t.Fatalf("replace 1: %v", err)
	}
	xminA, tsA := db007TradesVersion(t, pool, venueID, addr, "BTC", openA, closeA)
	xminB, tsB := db007TradesVersion(t, pool, venueID, addr, "ETH", openB, closeB)

	if err := repo.ReplaceTradesForDay(ctx, venueID, addr, day, trades); err != nil {
		t.Fatalf("replace 2: %v", err)
	}
	xminA2, tsA2 := db007TradesVersion(t, pool, venueID, addr, "BTC", openA, closeA)
	xminB2, tsB2 := db007TradesVersion(t, pool, venueID, addr, "ETH", openB, closeB)
	if xminA2 != xminA || xminB2 != xminB {
		t.Errorf("trade rows rewritten on identical recompute: BTC xmin %s->%s, ETH xmin %s->%s",
			xminA, xminA2, xminB, xminB2)
	}
	if !tsA2.Equal(tsA) || !tsB2.Equal(tsB) {
		t.Errorf("trade updated_at moved on identical recompute: BTC %v->%v ETH %v->%v",
			tsA, tsA2, tsB, tsB2)
	}
	if n := db007Count(t, pool, `SELECT COUNT(*)::int FROM trader_trades WHERE venue_id=$1 AND wallet_address=$2 AND closed_at >= $3 AND closed_at < $4`,
		venueID, addr, day, day.Add(24*time.Hour)); n != 2 {
		t.Errorf("trade row count = %d, want 2", n)
	}
	// Daily rollup behavior unchanged: still maintained per market.
	if n := db007Count(t, pool, `SELECT COUNT(*)::int FROM trader_market_daily_stats WHERE venue_id=$1 AND wallet_address=$2 AND stat_date = ($3::timestamptz AT TIME ZONE 'UTC')::date`,
		venueID, addr, day); n != 2 {
		t.Errorf("daily rollup rows = %d, want 2", n)
	}

	// Recompute with only BTC changed: BTC rewritten, ETH untouched.
	time.Sleep(10 * time.Millisecond)
	tradesChanged := []CompletedTrade{
		{Market: "BTC", Long: true, OpenTime: openA, CloseTime: closeA, Volume: 31000, PnL: 1500, Fees: 30, Fills: 3},
		{Market: "ETH", Long: false, OpenTime: openB, CloseTime: closeB, Volume: 5000, PnL: -100, Fees: 5, Fills: 2},
	}
	if err := repo.ReplaceTradesForDay(ctx, venueID, addr, day, tradesChanged); err != nil {
		t.Fatalf("replace 3: %v", err)
	}
	xminA3, tsA3 := db007TradesVersion(t, pool, venueID, addr, "BTC", openA, closeA)
	xminB3, tsB3 := db007TradesVersion(t, pool, venueID, addr, "ETH", openB, closeB)
	if xminA3 == xminA2 {
		t.Error("BTC trade not rewritten after volume change (same xmin)")
	}
	if !tsA3.After(tsA2) {
		t.Errorf("BTC trade updated_at not bumped: %v -> %v", tsA2, tsA3)
	}
	if xminB3 != xminB || !tsB3.Equal(tsB) {
		t.Errorf("unchanged ETH trade rewritten during mixed recompute: xmin %s->%s updated_at %v->%v",
			xminB, xminB3, tsB, tsB3)
	}
	var vol float64
	if err := pool.QueryRow(ctx, `SELECT volume::float8 FROM trader_trades WHERE venue_id=$1 AND wallet_address=$2 AND market='BTC' AND opened_at=$3 AND closed_at=$4`,
		venueID, addr, openA, closeA).Scan(&vol); err != nil {
		t.Fatalf("read volume: %v", err)
	}
	if vol != 31000 {
		t.Errorf("BTC volume = %v, want 31000", vol)
	}
}

// DB-007-05: ReplaceTradesForDay with empty input clears the entire day window
// (nil and empty slice), leaving other days of the same wallet untouched.
func TestRepo_ReplaceTradesForDay_EmptyClears(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	venueID := testVenue(t, pool)
	addr := testAddr()
	cleanupAddrs(t, pool, venueID, addr)
	if _, _, err := repo.UpsertRegistry(ctx, venueID, addr, SourceLeaderboard, nil, nil); err != nil {
		t.Fatalf("registry: %v", err)
	}

	day1 := time.Date(2026, 10, 19, 0, 0, 0, 0, time.UTC)
	day2 := time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC)
	tradeFor := func(day time.Time, market string) []CompletedTrade {
		return []CompletedTrade{{
			Market: market, Long: true,
			OpenTime: day.Add(1 * time.Hour), CloseTime: day.Add(2 * time.Hour),
			Volume: 1000, PnL: 10, Fees: 1, Fills: 1,
		}}
	}
	if err := repo.ReplaceTradesForDay(ctx, venueID, addr, day1, tradeFor(day1, "BTC")); err != nil {
		t.Fatalf("day1: %v", err)
	}
	if err := repo.ReplaceTradesForDay(ctx, venueID, addr, day2, tradeFor(day2, "ETH")); err != nil {
		t.Fatalf("day2: %v", err)
	}

	// nil clears day1 only.
	if err := repo.ReplaceTradesForDay(ctx, venueID, addr, day1, nil); err != nil {
		t.Fatalf("clear day1 nil: %v", err)
	}
	if n := db007Count(t, pool, `SELECT COUNT(*)::int FROM trader_trades WHERE venue_id=$1 AND wallet_address=$2 AND closed_at >= $3 AND closed_at < $4`,
		venueID, addr, day1, day1.Add(24*time.Hour)); n != 0 {
		t.Errorf("day1 rows after nil clear = %d, want 0", n)
	}
	if n := db007Count(t, pool, `SELECT COUNT(*)::int FROM trader_trades WHERE venue_id=$1 AND wallet_address=$2 AND closed_at >= $3 AND closed_at < $4`,
		venueID, addr, day2, day2.Add(24*time.Hour)); n != 1 {
		t.Errorf("day2 rows must be untouched, got %d", n)
	}
	if n := db007Count(t, pool, `SELECT COUNT(*)::int FROM trader_market_daily_stats WHERE venue_id=$1 AND wallet_address=$2 AND stat_date = ($3::timestamptz AT TIME ZONE 'UTC')::date`,
		venueID, addr, day1); n != 0 {
		t.Errorf("day1 rollup rows after nil clear = %d, want 0", n)
	}

	// Empty non-nil slice clears day1 too.
	if err := repo.ReplaceTradesForDay(ctx, venueID, addr, day1, tradeFor(day1, "BTC")); err != nil {
		t.Fatalf("day1 refill: %v", err)
	}
	if err := repo.ReplaceTradesForDay(ctx, venueID, addr, day1, []CompletedTrade{}); err != nil {
		t.Fatalf("clear day1 empty: %v", err)
	}
	if n := db007Count(t, pool, `SELECT COUNT(*)::int FROM trader_trades WHERE venue_id=$1 AND wallet_address=$2 AND closed_at >= $3 AND closed_at < $4`,
		venueID, addr, day1, day1.Add(24*time.Hour)); n != 0 {
		t.Errorf("day1 rows after empty-slice clear = %d, want 0", n)
	}
}

// DB-007-06: ReplaceTradesForDay deletes day-window rows whose key
// (market, opened_at, closed_at) is absent from the recomputed set, preserves
// retained keys without rewriting them, and inserts new keys.
func TestRepo_ReplaceTradesForDay_RemovesMissingKeys(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	venueID := testVenue(t, pool)
	addr := testAddr()
	cleanupAddrs(t, pool, venueID, addr)
	if _, _, err := repo.UpsertRegistry(ctx, venueID, addr, SourceLeaderboard, nil, nil); err != nil {
		t.Fatalf("registry: %v", err)
	}

	day := time.Date(2026, 10, 21, 0, 0, 0, 0, time.UTC)
	openA, closeA := day.Add(1*time.Hour), day.Add(2*time.Hour)
	openB, closeB := day.Add(3*time.Hour), day.Add(4*time.Hour)
	tradeA := CompletedTrade{Market: "BTC", Long: true, OpenTime: openA, CloseTime: closeA, Volume: 1000, PnL: 50, Fees: 2, Fills: 1}
	tradeB := CompletedTrade{Market: "ETH", Long: false, OpenTime: openB, CloseTime: closeB, Volume: 2000, PnL: -20, Fees: 3, Fills: 1}
	if err := repo.ReplaceTradesForDay(ctx, venueID, addr, day, []CompletedTrade{tradeA, tradeB}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	xminA, tsA := db007TradesVersion(t, pool, venueID, addr, "BTC", openA, closeA)

	// New recompute: A retained identically, B dropped, C added (same market as
	// A but a different key: different opened_at/closed_at).
	openC, closeC := day.Add(5*time.Hour), day.Add(6*time.Hour)
	tradeC := CompletedTrade{Market: "BTC", Long: true, OpenTime: openC, CloseTime: closeC, Volume: 4000, PnL: 200, Fees: 4, Fills: 2}
	if err := repo.ReplaceTradesForDay(ctx, venueID, addr, day, []CompletedTrade{tradeA, tradeC}); err != nil {
		t.Fatalf("recompute: %v", err)
	}

	// Missing key B removed.
	if n := db007Count(t, pool, `SELECT COUNT(*)::int FROM trader_trades WHERE venue_id=$1 AND wallet_address=$2 AND market='ETH' AND opened_at=$3 AND closed_at=$4`,
		venueID, addr, openB, closeB); n != 0 {
		t.Errorf("missing key ETH not removed: count=%d", n)
	}
	// Retained key A not rewritten.
	xminA2, tsA2 := db007TradesVersion(t, pool, venueID, addr, "BTC", openA, closeA)
	if xminA2 != xminA || !tsA2.Equal(tsA) {
		t.Errorf("retained key rewritten: xmin %s->%s updated_at %v->%v", xminA, xminA2, tsA, tsA2)
	}
	// New key C inserted with its data.
	var volC float64
	if err := pool.QueryRow(ctx, `SELECT volume::float8 FROM trader_trades WHERE venue_id=$1 AND wallet_address=$2 AND market='BTC' AND opened_at=$3 AND closed_at=$4`,
		venueID, addr, openC, closeC).Scan(&volC); err != nil {
		t.Fatalf("new key C missing: %v", err)
	}
	if volC != 4000 {
		t.Errorf("new key C volume = %v, want 4000", volC)
	}
	if n := db007Count(t, pool, `SELECT COUNT(*)::int FROM trader_trades WHERE venue_id=$1 AND wallet_address=$2 AND closed_at >= $3 AND closed_at < $4`,
		venueID, addr, day, day.Add(24*time.Hour)); n != 2 {
		t.Errorf("day row count = %d, want 2", n)
	}
}

// DB-007-07: UpsertBucketDetail with identical payload + refreshed_at must not
// rewrite the row; a changed payload (or refreshed_at) must update it.
func TestRepo_UpsertBucketDetail_Idempotent(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	venueID := testVenue(t, pool)

	kind := "pnl"
	bucketID := "db007-" + uuid.NewString()
	period := "7D"
	rangeCode := "30D"
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(),
			`DELETE FROM trader_bucket_detail WHERE venue_id=$1 AND kind=$2 AND bucket_id=$3 AND period=$4 AND range_code=$5`,
			venueID, kind, bucketID, period, rangeCode)
	})

	refreshed := time.Date(2026, 10, 12, 8, 0, 0, 0, time.UTC)
	payload := &BucketDetail{Kind: kind, BucketID: bucketID, WalletCount: 5, Sentiment: "bullish"}
	if err := repo.UpsertBucketDetail(ctx, venueID, kind, bucketID, period, rangeCode, payload, refreshed); err != nil {
		t.Fatalf("upsert 1: %v", err)
	}
	verQ := `SELECT xmin::text, refreshed_at FROM trader_bucket_detail WHERE venue_id=$1 AND kind=$2 AND bucket_id=$3 AND period=$4 AND range_code=$5`
	xmin1, ts1 := db007ReadVersion(t, pool, verQ, venueID, kind, bucketID, period, rangeCode)

	if err := repo.UpsertBucketDetail(ctx, venueID, kind, bucketID, period, rangeCode, payload, refreshed); err != nil {
		t.Fatalf("upsert 2: %v", err)
	}
	xmin2, ts2 := db007ReadVersion(t, pool, verQ, venueID, kind, bucketID, period, rangeCode)
	if xmin2 != xmin1 {
		t.Errorf("bucket detail rewritten on identical payload: xmin %s -> %s", xmin1, xmin2)
	}
	if !ts2.Equal(ts1) {
		t.Errorf("bucket detail refreshed_at moved on identical payload: %v -> %v", ts1, ts2)
	}

	// Changed payload must update.
	time.Sleep(10 * time.Millisecond)
	refreshed2 := refreshed.Add(time.Minute)
	payload2 := &BucketDetail{Kind: kind, BucketID: bucketID, WalletCount: 9, Sentiment: "bullish"}
	if err := repo.UpsertBucketDetail(ctx, venueID, kind, bucketID, period, rangeCode, payload2, refreshed2); err != nil {
		t.Fatalf("upsert 3: %v", err)
	}
	xmin3, ts3 := db007ReadVersion(t, pool, verQ, venueID, kind, bucketID, period, rangeCode)
	if xmin3 == xmin2 {
		t.Error("bucket detail not rewritten after payload change (same xmin)")
	}
	if !ts3.Equal(refreshed2) || !ts3.After(ts2) {
		t.Errorf("bucket detail refreshed_at = %v, want %v", ts3, refreshed2)
	}
	got, err := repo.GetBucketDetailPayload(ctx, venueID, kind, bucketID, period, rangeCode)
	if err != nil || got == nil || got.WalletCount != 9 {
		t.Fatalf("bucket detail payload not updated: %v %+v", err, got)
	}

	// Same payload but different refreshed_at must refresh the timestamp.
	time.Sleep(10 * time.Millisecond)
	refreshed3 := refreshed2.Add(time.Minute)
	if err := repo.UpsertBucketDetail(ctx, venueID, kind, bucketID, period, rangeCode, payload2, refreshed3); err != nil {
		t.Fatalf("upsert 4: %v", err)
	}
	xmin4, ts4 := db007ReadVersion(t, pool, verQ, venueID, kind, bucketID, period, rangeCode)
	if xmin4 == xmin3 {
		t.Error("bucket detail not rewritten after refreshed_at change (same xmin)")
	}
	if !ts4.Equal(refreshed3) {
		t.Errorf("bucket detail refreshed_at = %v, want %v", ts4, refreshed3)
	}
}

// DB-007-08: UpsertBucketCounts with identical counts must not rewrite the
// row (xmin + refreshed_at unchanged); changed counts must update it.
func TestRepo_UpsertBucketCounts_Idempotent(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	venueID := testVenue(t, pool)

	kind := "account"
	bucketID := "db007-" + uuid.NewString()
	period := "7D"
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(),
			`DELETE FROM trader_bucket_counts WHERE venue_id=$1 AND kind=$2 AND bucket_id=$3 AND period=$4`,
			venueID, kind, bucketID, period)
	})

	if err := repo.UpsertBucketCounts(ctx, venueID, kind, bucketID, period, 5, 3); err != nil {
		t.Fatalf("upsert 1: %v", err)
	}
	verQ := `SELECT xmin::text, refreshed_at FROM trader_bucket_counts WHERE venue_id=$1 AND kind=$2 AND bucket_id=$3 AND period=$4`
	xmin1, ts1 := db007ReadVersion(t, pool, verQ, venueID, kind, bucketID, period)

	time.Sleep(10 * time.Millisecond)
	if err := repo.UpsertBucketCounts(ctx, venueID, kind, bucketID, period, 5, 3); err != nil {
		t.Fatalf("upsert 2: %v", err)
	}
	xmin2, ts2 := db007ReadVersion(t, pool, verQ, venueID, kind, bucketID, period)
	if xmin2 != xmin1 {
		t.Errorf("bucket counts rewritten on identical counts: xmin %s -> %s", xmin1, xmin2)
	}
	if !ts2.Equal(ts1) {
		t.Errorf("bucket counts refreshed_at moved on identical counts: %v -> %v", ts1, ts2)
	}

	// Changed counts must update and bump refreshed_at.
	time.Sleep(10 * time.Millisecond)
	if err := repo.UpsertBucketCounts(ctx, venueID, kind, bucketID, period, 6, 3); err != nil {
		t.Fatalf("upsert 3: %v", err)
	}
	xmin3, ts3 := db007ReadVersion(t, pool, verQ, venueID, kind, bucketID, period)
	if xmin3 == xmin2 {
		t.Error("bucket counts not rewritten after wallet_count change (same xmin)")
	}
	if !ts3.After(ts2) {
		t.Errorf("bucket counts refreshed_at not bumped: %v -> %v", ts2, ts3)
	}
	var wc, mc int
	if err := pool.QueryRow(ctx,
		`SELECT wallet_count, markets_count FROM trader_bucket_counts WHERE venue_id=$1 AND kind=$2 AND bucket_id=$3 AND period=$4`,
		venueID, kind, bucketID, period).Scan(&wc, &mc); err != nil {
		t.Fatalf("read counts: %v", err)
	}
	if wc != 6 || mc != 3 {
		t.Errorf("counts = (%d,%d), want (6,3)", wc, mc)
	}
}
