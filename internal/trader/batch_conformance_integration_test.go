//go:build integration

package trader

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/qwerty7415963/go_be_arbitrage/internal/hyperliquid"
)

// zeroCallFake counts every upstream seam invocation; the batch conformance
// test requires exactly zero.
type zeroCallFake struct {
	calls atomic.Int64
}

func (f *zeroCallFake) count() { f.calls.Add(1) }

func (f *zeroCallFake) FetchClearinghouseState(context.Context, string, ...string) (*hyperliquid.ClearinghouseState, error) {
	f.count()
	return &hyperliquid.ClearinghouseState{}, nil
}
func (f *zeroCallFake) FetchPerpDexs(context.Context) ([]string, error) {
	f.count()
	return nil, nil
}
func (f *zeroCallFake) FetchSpotState(context.Context, string) (*hyperliquid.SpotState, error) {
	f.count()
	return &hyperliquid.SpotState{}, nil
}
func (f *zeroCallFake) FetchUserFills(context.Context, string) ([]hyperliquid.Fill, error) {
	f.count()
	return []hyperliquid.Fill{}, nil
}
func (f *zeroCallFake) FetchOpenOrders(context.Context, string, ...string) ([]hyperliquid.OpenOrder, error) {
	f.count()
	return []hyperliquid.OpenOrder{}, nil
}
func (f *zeroCallFake) FetchHistoricalOrders(context.Context, string) ([]hyperliquid.HistoricalOrder, error) {
	f.count()
	return []hyperliquid.HistoricalOrder{}, nil
}
func (f *zeroCallFake) FetchLedgerUpdates(context.Context, string, int64) ([]hyperliquid.LedgerUpdate, error) {
	f.count()
	return []hyperliquid.LedgerUpdate{}, nil
}
func (f *zeroCallFake) FetchFillsWindow(context.Context, string, int64, int64) ([]hyperliquid.Fill, bool, error) {
	f.count()
	return []hyperliquid.Fill{}, false, nil
}
func (f *zeroCallFake) FetchUserFunding(context.Context, string, int64, int64) ([]hyperliquid.FundingUpdate, error) {
	f.count()
	return []hyperliquid.FundingUpdate{}, nil
}
func (f *zeroCallFake) FetchPortfolio(context.Context, string) (map[string]hyperliquid.PortfolioSeries, error) {
	f.count()
	return map[string]hyperliquid.PortfolioSeries{}, nil
}

// TestHandler_BatchReadsIssueZeroHLCalls (W1): the documented batch paths
// (search, detail sync=1, performance sync=1) are DB-only.
func TestHandler_BatchReadsIssueZeroHLCalls(t *testing.T) {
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
	pnl, roi, vol := 10.0, 5.0, 1000.0
	tc := int64(3)
	if err := repo.UpsertPeriodMetrics(ctx, &PeriodMetrics{
		VenueID: venueID, WalletAddress: addr, Period: Period30D,
		AsOf: time.Now().UTC(), PnL: &pnl, ROI: &roi, Volume: &vol,
		TradeCount: &tc, DataStatus: DataReady, CalculationVersion: CurrentCalculationVersion,
	}); err != nil {
		t.Fatalf("period metrics: %v", err)
	}

	fake := &zeroCallFake{}
	svc := NewService(repo, nil, []byte("batch-conformance-secret-32bytes!"))
	svc.WithOnDemand(fake, NewOnDemandCache(LiveCacheTTL))

	gin.SetMode(gin.TestMode)
	r := gin.New()
	NewHandler(svc).RegisterRoutes(r.Group("/v1"))

	do := func(method, path, body string) (int, string) {
		var reader *strings.Reader
		if body == "" {
			reader = strings.NewReader("")
		} else {
			reader = strings.NewReader(body)
		}
		req := httptest.NewRequest(method, path, reader)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}

	if code, body := do(http.MethodPost, "/v1/traders/search",
		`{"venue":"`+testVenueCode+`","period":"30D","limit":10}`); code != http.StatusOK {
		t.Fatalf("search: %d %s", code, body)
	}
	if code, body := do(http.MethodGet,
		"/v1/traders/"+addr+"?sync=1&venue="+testVenueCode, ""); code != http.StatusOK {
		t.Fatalf("detail sync: %d %s", code, body)
	}
	if code, body := do(http.MethodGet,
		"/v1/traders/"+addr+"/performance?sync=1&venue="+testVenueCode+"&series_only=true", ""); code != http.StatusOK {
		t.Fatalf("performance sync: %d %s", code, body)
	}
	if got := fake.calls.Load(); got != 0 {
		t.Fatalf("batch paths must issue 0 upstream calls, got %d", got)
	}

	// Sanity: the sync payloads stay shaped as before (no wire change).
	code, body := do(http.MethodGet, "/v1/traders/"+addr+"?sync=1&venue="+testVenueCode, "")
	if code != http.StatusOK {
		t.Fatalf("detail sync reread: %d %s", code, body)
	}
	var resp struct {
		Success bool `json:"success"`
		Data    struct {
			MetricsSource string `json:"metrics_source"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &resp); err != nil || !resp.Success {
		t.Fatalf("detail payload: %s", body)
	}
	if resp.Data.MetricsSource != "synced" {
		t.Fatalf("metrics_source = %q, want synced", resp.Data.MetricsSource)
	}
}
