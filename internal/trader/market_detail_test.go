package trader

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

// MD-U-01: cache key ignores millisecond/time-of-day differences in from/to.
func TestMarketWalletsCacheKey_MillisNormalized(t *testing.T) {
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	from1 := time.Date(2026, 12, 1, 5, 3, 2, 123456789, time.UTC)
	from2 := time.Date(2026, 12, 1, 23, 59, 59, 999999999, time.UTC)
	to1 := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	to2 := time.Date(2026, 12, 7, 18, 45, 11, 42, time.UTC)

	mustEqual := func(a, b string) {
		t.Helper()
		if a != b {
			t.Fatalf("keys differ across time-of-day:\n a=%s\n b=%s", a, b)
		}
	}
	mustEqual(
		marketWalletsCacheKey("hyperliquid", "BTC", normalizeUTCDate(from1), normalizeUTCDate(to1), nil, nil, nil, nil, "volume", "desc", 1, 20),
		marketWalletsCacheKey("hyperliquid", "BTC", normalizeUTCDate(from2), normalizeUTCDate(to2), nil, nil, nil, nil, "volume", "desc", 1, 20),
	)
	if got := normalizeUTCDate(from2); !got.Equal(day) {
		t.Errorf("normalizeUTCDate = %v, want %v", got, day)
	}
}

// MD-U-02: distinct filters produce distinct cache keys; pointer identity is irrelevant.
func TestMarketWalletsCacheKey_FilterSensitivity(t *testing.T) {
	d1 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	d2 := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	win := 50.0
	trades := 5
	last := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	gid := uuid.New()

	base := marketWalletsCacheKey("hyperliquid", "BTC", d1, d2, nil, nil, nil, nil, "volume", "desc", 1, 20)
	cases := map[string]string{
		"win_rate_min": marketWalletsCacheKey("hyperliquid", "BTC", d1, d2, &win, nil, nil, nil, "volume", "desc", 1, 20),
		"trades_min":   marketWalletsCacheKey("hyperliquid", "BTC", d1, d2, nil, &trades, nil, nil, "volume", "desc", 1, 20),
		"last_trade":   marketWalletsCacheKey("hyperliquid", "BTC", d1, d2, nil, nil, &last, nil, "volume", "desc", 1, 20),
		"groups":       marketWalletsCacheKey("hyperliquid", "BTC", d1, d2, nil, nil, nil, []uuid.UUID{gid}, "volume", "desc", 1, 20),
		"sort":         marketWalletsCacheKey("hyperliquid", "BTC", d1, d2, nil, nil, nil, nil, "pnl", "desc", 1, 20),
		"page":         marketWalletsCacheKey("hyperliquid", "BTC", d1, d2, nil, nil, nil, nil, "volume", "desc", 2, 20),
	}
	for name, key := range cases {
		if key == base {
			t.Errorf("%s: key must differ from base", name)
		}
	}

	// A second pointer with the same value yields the same key (no pointer identity).
	win2 := 50.0
	if a, b := cases["win_rate_min"], marketWalletsCacheKey("hyperliquid", "BTC", d1, d2, &win2, nil, nil, nil, "volume", "desc", 1, 20); a != b {
		t.Error("equal filter value must produce equal key regardless of pointer identity")
	}
}

// MD-U-03: validation remains unchanged and rejects before touching the repo.
func TestMarketWallets_Validation(t *testing.T) {
	svc := &Service{}
	ctx := context.Background()
	now := time.Now().UTC()
	winBad := 101.0
	tradesBad := -1

	cases := []struct {
		name      string
		market    string
		win       *float64
		trades    *int
		sort, dir string
	}{
		{name: "empty market", market: "", sort: "volume", dir: "desc"},
		{name: "invalid sort", market: "BTC", sort: "bogus", dir: "desc"},
		{name: "invalid dir", market: "BTC", sort: "volume", dir: "sideways"},
		{name: "win_rate out of range", market: "BTC", win: &winBad, sort: "volume", dir: "desc"},
		{name: "negative trades", market: "BTC", trades: &tradesBad, sort: "volume", dir: "desc"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.MarketWallets(ctx, "", tc.market, now.AddDate(0, 0, -7), now, tc.win, tc.trades, nil, nil, tc.sort, tc.dir, 1, 20); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}
