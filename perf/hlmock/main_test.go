package main

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/qwerty7415963/go_be_arbitrage/internal/hyperliquid"
)

func TestMockContractWithRealClient(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(newMux(func() time.Time { return now }))
	defer srv.Close()

	ctx := context.Background()
	c := hyperliquid.NewClient(srv.URL, 2*time.Second, 0).WithStatsBaseURL(srv.URL)
	addr := "0x1111111111111111111111111111111111111111"

	dexes, err := c.FetchPerpDexs(ctx)
	if err != nil || len(dexes) != 0 {
		t.Fatalf("perpDexs: %v %v", dexes, err)
	}
	mids, err := c.FetchAllMids(ctx)
	if err != nil || mids["BTC"] == "" {
		t.Fatalf("allMids: %v %v", mids, err)
	}
	state, err := c.FetchClearinghouseState(ctx, addr)
	if err != nil || len(state.AssetPositions) != 2 || state.MarginSummary.AccountValue == "" {
		t.Fatalf("clearinghouse: %+v %v", state, err)
	}
	emptyState, err := c.FetchClearinghouseState(ctx, addr, "xyz")
	if err != nil || len(emptyState.AssetPositions) != 0 {
		t.Fatalf("named dex clearinghouse: %+v %v", emptyState, err)
	}
	spot, err := c.FetchSpotState(ctx, addr)
	if err != nil || len(spot.Balances) != 2 {
		t.Fatalf("spot: %+v %v", spot, err)
	}
	fills, err := c.FetchUserFills(ctx, addr)
	if err != nil || len(fills) != 40 {
		t.Fatalf("userFills: len=%d err=%v", len(fills), err)
	}
	for i := 1; i < len(fills); i++ {
		if fills[i].Time > fills[i-1].Time {
			t.Fatalf("fills not newest-first at %d", i)
		}
	}
	dayStart := now.Add(-24 * time.Hour).UnixMilli()
	window, truncated, err := c.FetchFillsWindow(ctx, addr, dayStart, now.UnixMilli())
	if err != nil || truncated || len(window) != 4 {
		t.Fatalf("1D fills window: len=%d truncated=%v err=%v", len(window), truncated, err)
	}
	monthStart := now.Add(-30 * 24 * time.Hour).UnixMilli()
	window, _, err = c.FetchFillsWindow(ctx, addr, monthStart, now.UnixMilli())
	if err != nil || len(window) != 40 {
		t.Fatalf("30D fills window: len=%d err=%v", len(window), err)
	}
	funding, err := c.FetchUserFunding(ctx, addr, monthStart, now.UnixMilli())
	if err != nil || len(funding) == 0 {
		t.Fatalf("userFunding: len=%d err=%v", len(funding), err)
	}
	open, err := c.FetchFrontendOpenOrders(ctx, addr)
	if err != nil || len(open) != 3 {
		t.Fatalf("frontendOpenOrders: len=%d err=%v", len(open), err)
	}
	if openDex, err := c.FetchFrontendOpenOrders(ctx, addr, "xyz"); err != nil || len(openDex) != 0 {
		t.Fatalf("named dex orders: len=%d err=%v", len(openDex), err)
	}
	hist, err := c.FetchHistoricalOrders(ctx, addr)
	if err != nil || len(hist) != 3 {
		t.Fatalf("historicalOrders: len=%d err=%v", len(hist), err)
	}
	ledger, err := c.FetchLedgerUpdates(ctx, addr, monthStart)
	if err != nil || len(ledger) != 3 {
		t.Fatalf("ledger: len=%d err=%v", len(ledger), err)
	}
	port, err := c.FetchPortfolio(ctx, addr)
	if err != nil {
		t.Fatalf("portfolio: %v", err)
	}
	for _, w := range []string{"day", "week", "month", "allTime", "perpDay", "perpWeek", "perpMonth", "perpAllTime"} {
		if len(port[w].AccountValue) == 0 || len(port[w].PnL) == 0 {
			t.Fatalf("portfolio window %s empty", w)
		}
	}
	lb, err := c.FetchLeaderboard(ctx)
	if err != nil || len(lb) != 0 {
		t.Fatalf("leaderboard: len=%d err=%v", len(lb), err)
	}
	if _, err := c.FetchPerpCoins(ctx); err == nil {
		t.Fatal("expected empty meta universe error to keep WS discovery idle")
	}
}
