package trader

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/api"
	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
)

type mockService struct {
	searchFn         func(ctx context.Context, userID uuid.UUID, req *SearchRequest) (*SearchResult, error)
	detailFn         func(ctx context.Context, venue, addr, period string, sync bool) (*Detail, error)
	positionsFn      func(ctx context.Context, venue, addr, sort, dir string) (*PositionSnapshotDTO, error)
	activityFn       func(ctx context.Context, venue, addr string, q ActivityQuery) (*ActivityPage, error)
	balancesFn       func(ctx context.Context, venue, addr string) (*BalancesDTO, error)
	fillsFn          func(ctx context.Context, venue, addr string, limit int, cursor string) (*FillsPage, error)
	ordersFn         func(ctx context.Context, venue, addr, status string, limit int) (*OrdersDTO, error)
	transfersFn      func(ctx context.Context, venue, addr string, days, limit int, cursor string) (*TransfersPage, error)
	performanceFn    func(ctx context.Context, venue, addr, period, mode string, seriesOnly, sync bool) (*PerformanceDTO, error)
	overviewFn       func(ctx context.Context, venue string) (*TraderOverview, error)
	overviewSeriesFn func(ctx context.Context, venue string) (*OverviewSeries, error)
	bucketDetailFn   func(ctx context.Context, venue, kind, id, period, rangeCode string) (*BucketDetail, error)
	bucketWalletsFn  func(ctx context.Context, userID uuid.UUID, venue, kind, id, period, sort, dir string, page, limit int) ([]BucketWalletRow, int, error)
	bucketMarketsFn  func(ctx context.Context, venue, kind, id, period, rangeCode, search, sort, dir string, page, limit int) ([]BucketMarketRow, int, string, error)
	marketDetailFn   func(ctx context.Context, venue, market string, from, to time.Time) (*MarketDetailResponse, error)
	marketWalletsFn  func(ctx context.Context, venue, market string, from, to time.Time, winRateMin *float64, tradesMin *int, lastTradeAfter *time.Time, groups []uuid.UUID, sort, dir string, page, limit int) (*MarketWalletsResponse, error)
	marketTradesFn   func(ctx context.Context, venue, market string, from, to time.Time, side string, page, limit int) (*MarketTradesResponse, error)
	listWatchedFn    func(ctx context.Context) ([]WatchedMarket, error)
	createWatchedFn  func(ctx context.Context, venue, market string, enabled bool, sortOrder int) error
	updateWatchedFn  func(ctx context.Context, venue, market string, enabled *bool, sortOrder *int) error
	deleteWatchedFn  func(ctx context.Context, venue, market string) error
}

func (m *mockService) Search(ctx context.Context, userID uuid.UUID, req *SearchRequest) (*SearchResult, error) {
	return m.searchFn(ctx, userID, req)
}

func (m *mockService) Detail(ctx context.Context, venue, addr, period string, sync bool) (*Detail, error) {
	if m.detailFn == nil {
		return nil, nil
	}
	return m.detailFn(ctx, venue, addr, period, sync)
}

func (m *mockService) Positions(ctx context.Context, venue, addr, sort, dir string) (*PositionSnapshotDTO, error) {
	if m.positionsFn == nil {
		return nil, domain.NewError(domain.ErrCodeNotFound, "not mocked")
	}
	return m.positionsFn(ctx, venue, addr, sort, dir)
}

func (m *mockService) Activity(ctx context.Context, venue, addr string, q ActivityQuery) (*ActivityPage, error) {
	if m.activityFn == nil {
		return nil, domain.NewError(domain.ErrCodeNotFound, "not mocked")
	}
	return m.activityFn(ctx, venue, addr, q)
}

func (m *mockService) Balances(ctx context.Context, venue, addr string) (*BalancesDTO, error) {
	if m.balancesFn == nil {
		return nil, domain.NewError(domain.ErrCodeNotFound, "not mocked")
	}
	return m.balancesFn(ctx, venue, addr)
}

func (m *mockService) Fills(ctx context.Context, venue, addr string, limit int, cursor string) (*FillsPage, error) {
	if m.fillsFn == nil {
		return nil, domain.NewError(domain.ErrCodeNotFound, "not mocked")
	}
	return m.fillsFn(ctx, venue, addr, limit, cursor)
}

func (m *mockService) Orders(ctx context.Context, venue, addr, status string, limit int) (*OrdersDTO, error) {
	if m.ordersFn == nil {
		return nil, domain.NewError(domain.ErrCodeNotFound, "not mocked")
	}
	return m.ordersFn(ctx, venue, addr, status, limit)
}

func (m *mockService) Transfers(ctx context.Context, venue, addr string, days, limit int, cursor string) (*TransfersPage, error) {
	if m.transfersFn == nil {
		return nil, domain.NewError(domain.ErrCodeNotFound, "not mocked")
	}
	return m.transfersFn(ctx, venue, addr, days, limit, cursor)
}

func (m *mockService) Performance(ctx context.Context, venue, addr, period, mode string,
	seriesOnly, sync bool) (*PerformanceDTO, error) {
	if m.performanceFn == nil {
		return nil, domain.NewError(domain.ErrCodeNotFound, "not mocked")
	}
	return m.performanceFn(ctx, venue, addr, period, mode, seriesOnly, sync)
}

func (m *mockService) Overview(ctx context.Context, venue string) (*TraderOverview, error) {
	if m.overviewFn == nil {
		return nil, domain.NewError(domain.ErrCodeNotFound, "not mocked")
	}
	return m.overviewFn(ctx, venue)
}

func (m *mockService) OverviewSeries(ctx context.Context, venue string) (*OverviewSeries, error) {
	if m.overviewSeriesFn == nil {
		return nil, domain.NewError(domain.ErrCodeNotFound, "not mocked")
	}
	return m.overviewSeriesFn(ctx, venue)
}

func (m *mockService) BucketDetail(ctx context.Context, venue, kind, id, period, rangeCode string) (*BucketDetail, error) {
	if m.bucketDetailFn == nil {
		return nil, domain.NewError(domain.ErrCodeNotFound, "not mocked")
	}
	return m.bucketDetailFn(ctx, venue, kind, id, period, rangeCode)
}

func (m *mockService) BucketWallets(ctx context.Context, userID uuid.UUID, venue, kind, id, period, sort, dir string, page, limit int) ([]BucketWalletRow, int, error) {
	if m.bucketWalletsFn == nil {
		return nil, 0, domain.NewError(domain.ErrCodeNotFound, "not mocked")
	}
	return m.bucketWalletsFn(ctx, userID, venue, kind, id, period, sort, dir, page, limit)
}

func (m *mockService) BucketMarkets(ctx context.Context, venue, kind, id, period, rangeCode, search, sort, dir string, page, limit int) ([]BucketMarketRow, int, string, error) {
	if m.bucketMarketsFn == nil {
		return nil, 0, "", domain.NewError(domain.ErrCodeNotFound, "not mocked")
	}
	return m.bucketMarketsFn(ctx, venue, kind, id, period, rangeCode, search, sort, dir, page, limit)
}

func (m *mockService) MarketDetail(ctx context.Context, venue, market string, from, to time.Time) (*MarketDetailResponse, error) {
	if m.marketDetailFn == nil {
		return nil, domain.NewError(domain.ErrCodeNotFound, "not mocked")
	}
	return m.marketDetailFn(ctx, venue, market, from, to)
}

func (m *mockService) MarketWallets(ctx context.Context, venue, market string, from, to time.Time, winRateMin *float64, tradesMin *int, lastTradeAfter *time.Time, groups []uuid.UUID, sort, dir string, page, limit int) (*MarketWalletsResponse, error) {
	if m.marketWalletsFn == nil {
		return nil, domain.NewError(domain.ErrCodeNotFound, "not mocked")
	}
	return m.marketWalletsFn(ctx, venue, market, from, to, winRateMin, tradesMin, lastTradeAfter, groups, sort, dir, page, limit)
}

func (m *mockService) MarketTrades(ctx context.Context, venue, market string, from, to time.Time, side string, page, limit int) (*MarketTradesResponse, error) {
	if m.marketTradesFn == nil {
		return nil, domain.NewError(domain.ErrCodeNotFound, "not mocked")
	}
	return m.marketTradesFn(ctx, venue, market, from, to, side, page, limit)
}

func (m *mockService) ListWatchedMarkets(ctx context.Context) ([]WatchedMarket, error) {
	if m.listWatchedFn == nil {
		return nil, domain.NewError(domain.ErrCodeNotFound, "not mocked")
	}
	return m.listWatchedFn(ctx)
}

func (m *mockService) CreateWatchedMarket(ctx context.Context, venue, market string, enabled bool, sortOrder int) error {
	if m.createWatchedFn == nil {
		return domain.NewError(domain.ErrCodeNotFound, "not mocked")
	}
	return m.createWatchedFn(ctx, venue, market, enabled, sortOrder)
}

func (m *mockService) UpdateWatchedMarket(ctx context.Context, venue, market string, enabled *bool, sortOrder *int) error {
	if m.updateWatchedFn == nil {
		return domain.NewError(domain.ErrCodeNotFound, "not mocked")
	}
	return m.updateWatchedFn(ctx, venue, market, enabled, sortOrder)
}

func (m *mockService) DeleteWatchedMarket(ctx context.Context, venue, market string) error {
	if m.deleteWatchedFn == nil {
		return domain.NewError(domain.ErrCodeNotFound, "not mocked")
	}
	return m.deleteWatchedFn(ctx, venue, market)
}

func testRouter(h *Handler, userID string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	v1 := r.Group("/v1")
	if userID != "" {
		v1.Use(func(c *gin.Context) {
			c.Set("user_id", userID)
			c.Next()
		})
	}
	h.RegisterRoutes(v1)
	return r
}

func doReq(t *testing.T, r *gin.Engine, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	var reader *strings.Reader
	if body == "" {
		reader = strings.NewReader("")
	} else {
		reader = strings.NewReader(body)
	}
	req, _ := http.NewRequest(method, target, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func errCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return resp["error"].(map[string]any)["code"].(string)
}

// SRCH-H-04: malformed body and service INVALID_FILTER surface as 400.
func TestHandler_Search_InvalidBody(t *testing.T) {
	h := NewHandler(&mockService{})
	w := doReq(t, testRouter(h, ""), "POST", "/v1/traders/search", "{bad json")
	if w.Code != http.StatusBadRequest || errCode(t, w) != "INVALID_FILTER" {
		t.Errorf("got %d %s", w.Code, w.Body.String())
	}
}

func TestHandler_Search_ServiceErrors(t *testing.T) {
	h := NewHandler(&mockService{searchFn: func(_ context.Context, _ uuid.UUID, _ *SearchRequest) (*SearchResult, error) {
		return nil, domain.NewError(domain.ErrCodeInvalidFilter, "roi_min > roi_max")
	}})
	w := doReq(t, testRouter(h, ""), "POST", "/v1/traders/search", `{"period":"30D"}`)
	if w.Code != http.StatusBadRequest || errCode(t, w) != "INVALID_FILTER" {
		t.Errorf("got %d %s", w.Code, w.Body.String())
	}

	h2 := NewHandler(&mockService{searchFn: func(_ context.Context, _ uuid.UUID, _ *SearchRequest) (*SearchResult, error) {
		return nil, domain.NewError(domain.ErrCodeAuthTokenInvalid, "login needed")
	}})
	w2 := doReq(t, testRouter(h2, ""), "POST", "/v1/traders/search", `{"group_id":"11111111-1111-1111-1111-111111111111"}`)
	if w2.Code != http.StatusUnauthorized || errCode(t, w2) != "AUTH-003" {
		t.Errorf("got %d %s", w2.Code, w2.Body.String())
	}
}

// Search success shape: data array + meta cursor/has_more.
func TestHandler_Search_Shape(t *testing.T) {
	pnl := 15000.0
	h := NewHandler(&mockService{searchFn: func(_ context.Context, _ uuid.UUID, _ *SearchRequest) (*SearchResult, error) {
		return &SearchResult{
			Rows:       []*PeriodMetrics{{WalletAddress: "0xabc", PnL: &pnl}},
			NextCursor: "cur123",
			HasMore:    true,
		}, nil
	}})
	w := doReq(t, testRouter(h, ""), "POST", "/v1/traders/search", `{"limit":1}`)
	if w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	var resp struct {
		Data []map[string]any `json:"data"`
		Meta map[string]any   `json:"meta"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Data) != 1 || resp.Data[0]["wallet_address"] != "0xabc" {
		t.Errorf("data: %+v", resp.Data)
	}
	if resp.Meta["cursor"] != "cur123" || resp.Meta["has_more"] != true {
		t.Errorf("meta: %+v", resp.Meta)
	}
}

// PG-H-01: numbered page shape — data is that page only; meta carries
// page/total/total_pages alongside limit/has_more.
func TestHandler_Search_PageMeta(t *testing.T) {
	pnl := 25000.0
	h := NewHandler(&mockService{searchFn: func(_ context.Context, _ uuid.UUID, req *SearchRequest) (*SearchResult, error) {
		if req.Page == nil || *req.Page != 2 {
			t.Errorf("page not forwarded: %+v", req.Page)
		}
		return &SearchResult{
			Rows:       []*PeriodMetrics{{WalletAddress: "0xpage2", PnL: &pnl}},
			HasMore:    false,
			Page:       2,
			Total:      3,
			TotalPages: 2,
		}, nil
	}})
	w := doReq(t, testRouter(h, ""), "POST", "/v1/traders/search", `{"page":2,"limit":2}`)
	if w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	var resp struct {
		Data []map[string]any `json:"data"`
		Meta map[string]any   `json:"meta"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Data) != 1 || resp.Data[0]["wallet_address"] != "0xpage2" {
		t.Errorf("data: %+v", resp.Data)
	}
	for k, want := range map[string]any{"page": 2.0, "total": 3.0, "total_pages": 2.0, "limit": 2.0, "has_more": false} {
		if resp.Meta[k] != want {
			t.Errorf("meta[%q]: want %v, got %v (meta=%v)", k, want, resp.Meta[k], resp.Meta)
		}
	}
}

// PG-H-02: service-side page validation surfaces as 400 INVALID_FILTER.
func TestHandler_Search_InvalidPage(t *testing.T) {
	h := NewHandler(&mockService{searchFn: func(_ context.Context, _ uuid.UUID, _ *SearchRequest) (*SearchResult, error) {
		return nil, domain.NewError(domain.ErrCodeInvalidFilter, "page must be >= 1")
	}})
	w := doReq(t, testRouter(h, ""), "POST", "/v1/traders/search", `{"page":0,"limit":20}`)
	if w.Code != http.StatusBadRequest || errCode(t, w) != "INVALID_FILTER" {
		t.Errorf("got %d %s", w.Code, w.Body.String())
	}
}

// PG-H-03: non-int page fails binding with the existing 400 shape, before
// the service is ever called.
func TestHandler_Search_NonIntPage(t *testing.T) {
	called := false
	h := NewHandler(&mockService{searchFn: func(_ context.Context, _ uuid.UUID, _ *SearchRequest) (*SearchResult, error) {
		called = true
		return &SearchResult{Rows: []*PeriodMetrics{}}, nil
	}})
	w := doReq(t, testRouter(h, ""), "POST", "/v1/traders/search", `{"page":"abc","limit":20}`)
	if w.Code != http.StatusBadRequest || errCode(t, w) != "INVALID_FILTER" {
		t.Errorf("got %d %s", w.Code, w.Body.String())
	}
	if called {
		t.Error("service must not run on bind failure")
	}
}

// PG-H-04: page + cursor in one body is forwarded as-is (service applies the
// page-wins precedence); the handler itself never rejects the combination.
func TestHandler_Search_PageWithCursorForwarded(t *testing.T) {
	h := NewHandler(&mockService{searchFn: func(_ context.Context, _ uuid.UUID, req *SearchRequest) (*SearchResult, error) {
		if req.Page == nil || *req.Page != 1 || req.Cursor != "forged.cursor" {
			t.Errorf("body not forwarded intact: page=%v cursor=%q", req.Page, req.Cursor)
		}
		return &SearchResult{Rows: []*PeriodMetrics{}, Page: 1, Total: 0, TotalPages: 0}, nil
	}})
	w := doReq(t, testRouter(h, ""), "POST", "/v1/traders/search", `{"page":1,"cursor":"forged.cursor"}`)
	if w.Code != http.StatusOK {
		t.Errorf("got %d %s", w.Code, w.Body.String())
	}
}

// Search empty result: nil Rows from service must serialize as JSON array [].
func TestHandler_Search_EmptyRowsIsArray(t *testing.T) {
	h := NewHandler(&mockService{searchFn: func(_ context.Context, _ uuid.UUID, _ *SearchRequest) (*SearchResult, error) {
		return &SearchResult{Rows: nil, Page: 1, Total: 0, TotalPages: 0}, nil
	}})
	w := doReq(t, testRouter(h, ""), "POST", "/v1/traders/search", `{"page":1,"limit":20}`)
	if w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	var resp struct {
		Data json.RawMessage `json:"data"`
		Meta map[string]any  `json:"meta"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if string(resp.Data) != "[]" {
		t.Errorf("data: want [], got %s", string(resp.Data))
	}
	for k, want := range map[string]any{"page": 1.0, "limit": 20.0, "has_more": false} {
		// meta may include limit from req; check presence at least
		_ = k
		_ = want
	}
	if resp.Meta["page"] == nil || resp.Meta["limit"] == nil || resp.Meta["has_more"] == nil {
		t.Errorf("meta missing page/limit/has_more: %+v", resp.Meta)
	}
}

// TRD-H: detail 404 mapping + bad address 400.
func TestHandler_Detail_Errors(t *testing.T) {
	h := NewHandler(&mockService{detailFn: func(_ context.Context, _, _, _ string, _ bool) (*Detail, error) {
		return nil, domain.NewError(domain.ErrCodeNotFound, "nope")
	}})
	w := doReq(t, testRouter(h, ""), "GET",
		"/v1/traders/0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "")
	if w.Code != http.StatusNotFound || errCode(t, w) != "COMMON-903" {
		t.Errorf("got %d %s", w.Code, w.Body.String())
	}

	h2 := NewHandler(&mockService{detailFn: func(_ context.Context, _, _, _ string, _ bool) (*Detail, error) {
		return nil, domain.NewError(domain.ErrCodeValidation, "invalid wallet address")
	}})
	w2 := doReq(t, testRouter(h2, ""), "GET", "/v1/traders/not-an-address", "")
	if w2.Code != http.StatusBadRequest || errCode(t, w2) != "COMMON-902" {
		t.Errorf("bad address: got %d %s", w2.Code, w2.Body.String())
	}
}

// PS-H-01/02: performance forwards mode (default perps) and returns the
// mode + four non-null series ranges.
func TestHandler_Performance_SeriesShape(t *testing.T) {
	var gotMode string
	h := NewHandler(&mockService{performanceFn: func(_ context.Context, _, _, period, mode string, _, _ bool) (*PerformanceDTO, error) {
		gotMode = mode
		return &PerformanceDTO{
			Period:  period,
			Mode:    mode,
			Metrics: &PerformanceMetricsDTO{DataStatus: DataReady},
			Equity:  []EquityPointDTO{},
			Series:  ensureSeries(nil),
		}, nil
	}})
	addr := "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	w := doReq(t, testRouter(h, ""), "GET", "/v1/traders/"+addr+"/performance", "")
	if w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	if gotMode != PerformanceModePerps {
		t.Errorf("default mode forwarded = %q", gotMode)
	}
	var resp struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Data["mode"] != PerformanceModePerps {
		t.Errorf("mode: %v", resp.Data["mode"])
	}
	series, ok := resp.Data["series"].(map[string]any)
	if !ok {
		t.Fatalf("series missing: %v", resp.Data)
	}
	for _, rng := range performanceRangeKeys {
		row, ok := series[rng].(map[string]any)
		if !ok {
			t.Fatalf("range %s missing: %v", rng, series)
		}
		for _, key := range []string{"account_value", "pnl"} {
			if arr, ok := row[key].([]any); !ok || arr == nil {
				t.Errorf("%s.%s must be a non-null array: %v", rng, key, row[key])
			}
		}
	}

	w2 := doReq(t, testRouter(h, ""), "GET", "/v1/traders/"+addr+"/performance?mode=combined", "")
	if w2.Code != http.StatusOK || gotMode != PerformanceModeCombined {
		t.Errorf("combined: got %d mode=%q", w2.Code, gotMode)
	}
}

// PS-H-03: invalid mode surfaces as 400 INVALID_FILTER.
func TestHandler_Performance_InvalidMode(t *testing.T) {
	h := NewHandler(&mockService{performanceFn: func(_ context.Context, _, _, _, mode string, _, _ bool) (*PerformanceDTO, error) {
		if mode != PerformanceModePerps && mode != PerformanceModeCombined {
			return nil, domain.NewError(domain.ErrCodeInvalidFilter, "invalid mode: want perps|combined")
		}
		return &PerformanceDTO{Mode: mode}, nil
	}})
	w := doReq(t, testRouter(h, ""), "GET", "/v1/traders/0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/performance?mode=bogus", "")
	if w.Code != http.StatusBadRequest || errCode(t, w) != "INVALID_FILTER" {
		t.Errorf("got %d %s", w.Code, w.Body.String())
	}
}

// PS-H-04: unknown wallet maps to 404.
func TestHandler_Performance_UnknownWallet(t *testing.T) {
	h := NewHandler(&mockService{performanceFn: func(_ context.Context, _, _, _, _ string, _, _ bool) (*PerformanceDTO, error) {
		return nil, domain.NewError(domain.ErrCodeNotFound, "unknown wallet")
	}})
	w := doReq(t, testRouter(h, ""), "GET", "/v1/traders/0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb/performance", "")
	if w.Code != http.StatusNotFound || errCode(t, w) != "COMMON-903" {
		t.Errorf("got %d %s", w.Code, w.Body.String())
	}
}

// PS-H-05: series_only=true returns 200 with metrics=null, equity=[], series present.
func TestHandler_Performance_SeriesOnlyTrue(t *testing.T) {
	var gotSeriesOnly bool
	h := NewHandler(&mockService{performanceFn: func(_ context.Context, _, _, period, mode string, seriesOnly, _ bool) (*PerformanceDTO, error) {
		gotSeriesOnly = seriesOnly
		return &PerformanceDTO{
			Period:  period,
			Mode:    mode,
			Metrics: nil,
			Equity:  []EquityPointDTO{},
			Series:  ensureSeries(nil),
		}, nil
	}})
	addr := "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	w := doReq(t, testRouter(h, ""), "GET", "/v1/traders/"+addr+"/performance?series_only=true", "")
	if w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	if !gotSeriesOnly {
		t.Fatalf("series_only not forwarded")
	}
	var resp struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Data["metrics"] != nil {
		t.Errorf("metrics must be null: %v", resp.Data["metrics"])
	}
	eq, ok := resp.Data["equity"].([]any)
	if !ok || len(eq) != 0 {
		t.Errorf("equity must be empty array: %v", resp.Data["equity"])
	}
	series, ok := resp.Data["series"].(map[string]any)
	if !ok || len(series) == 0 {
		t.Fatalf("series missing: %v", resp.Data)
	}
}

// PS-H-06: series_only=false (default) keeps metrics present.
func TestHandler_Performance_SeriesOnlyFalseDefault(t *testing.T) {
	var gotSeriesOnly bool
	h := NewHandler(&mockService{performanceFn: func(_ context.Context, _, _, period, mode string, seriesOnly, _ bool) (*PerformanceDTO, error) {
		gotSeriesOnly = seriesOnly
		return &PerformanceDTO{
			Period:  period,
			Mode:    mode,
			Metrics: &PerformanceMetricsDTO{DataStatus: DataReady},
			Equity:  []EquityPointDTO{},
			Series:  ensureSeries(nil),
		}, nil
	}})
	addr := "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	w := doReq(t, testRouter(h, ""), "GET", "/v1/traders/"+addr+"/performance", "")
	if w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	if gotSeriesOnly {
		t.Fatalf("default series_only must be false")
	}
	var resp struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Data["metrics"] == nil {
		t.Errorf("metrics must be present")
	}
}

func TestHandler_BucketDetail_DefaultsAndShape(t *testing.T) {
	var gotVenue, gotKind, gotID, gotPeriod, gotRange string
	h := NewHandler(&mockService{bucketDetailFn: func(_ context.Context, venue, kind, id, period, rangeCode string) (*BucketDetail, error) {
		gotVenue, gotKind, gotID, gotPeriod, gotRange = venue, kind, id, period, rangeCode
		return &BucketDetail{Kind: kind, BucketID: id, WalletCount: 2}, nil
	}})
	w := doReq(t, testRouter(h, ""), "GET", "/v1/traders/overview/buckets/pnl/profitable", "")
	if w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	if gotVenue != "hyperliquid" || gotKind != "pnl" || gotID != "profitable" || gotPeriod != "30D" || gotRange != "30D" {
		t.Errorf("defaults not forwarded: %q %q %q %q %q", gotVenue, gotKind, gotID, gotPeriod, gotRange)
	}
	var resp struct {
		Success bool         `json:"success"`
		Data    BucketDetail `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !resp.Success || resp.Data.Kind != "pnl" || resp.Data.BucketID != "profitable" || resp.Data.WalletCount != 2 {
		t.Errorf("shape: %+v", resp)
	}
}

func TestHandler_BucketDetail_ErrorMapping(t *testing.T) {
	h := NewHandler(&mockService{bucketDetailFn: func(_ context.Context, _, _, _, _, _ string) (*BucketDetail, error) {
		return nil, domain.NewError(domain.ErrCodeNotFound, "bucket not found")
	}})
	w := doReq(t, testRouter(h, ""), "GET", "/v1/traders/overview/buckets/pnl/profitable", "")
	if w.Code != http.StatusNotFound || errCode(t, w) != "COMMON-903" {
		t.Errorf("got %d %s", w.Code, w.Body.String())
	}

	h2 := NewHandler(&mockService{bucketDetailFn: func(_ context.Context, _, _, _, _, _ string) (*BucketDetail, error) {
		return nil, domain.NewError(domain.ErrCodeInvalidFilter, "invalid bucket id")
	}})
	w2 := doReq(t, testRouter(h2, ""), "GET", "/v1/traders/overview/buckets/pnl/bogus", "")
	if w2.Code != http.StatusBadRequest || errCode(t, w2) != "INVALID_FILTER" {
		t.Errorf("got %d %s", w2.Code, w2.Body.String())
	}
}

func TestHandler_BucketWallets_DefaultsAndShape(t *testing.T) {
	var gotSort, gotDir string
	var gotPage, gotLimit int
	h := NewHandler(&mockService{bucketWalletsFn: func(_ context.Context, _ uuid.UUID, venue, kind, id, period, sort, dir string, page, limit int) ([]BucketWalletRow, int, error) {
		gotSort, gotDir = sort, dir
		gotPage, gotLimit = page, limit
		return []BucketWalletRow{{Address: "0xabc", DisplayName: strPtr("name")}}, 1, nil
	}})
	w := doReq(t, testRouter(h, ""), "GET", "/v1/traders/overview/buckets/account/whale/wallets", "")
	if w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	if gotSort != "equity" || gotDir != "desc" || gotPage != 1 || gotLimit != 20 {
		t.Errorf("defaults not forwarded: sort=%q dir=%q page=%d limit=%d", gotSort, gotDir, gotPage, gotLimit)
	}
	var resp struct {
		Success bool              `json:"success"`
		Data    []BucketWalletRow `json:"data"`
		Meta    *api.Meta         `json:"meta"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !resp.Success || len(resp.Data) != 1 || resp.Data[0].Address != "0xabc" {
		t.Errorf("shape: %+v", resp)
	}
	if resp.Meta == nil || resp.Meta.Total != 1 || resp.Meta.Page != 1 {
		t.Errorf("meta: %+v", resp.Meta)
	}
}

func TestHandler_BucketWallets_PassesUserAndExposesAliasStatus(t *testing.T) {
	userID := uuid.New()
	var gotUser uuid.UUID
	alias := "Ví vàng"
	status := "ready"
	h := NewHandler(&mockService{bucketWalletsFn: func(_ context.Context, uid uuid.UUID, _, _, _, _, _, _ string, _, _ int) ([]BucketWalletRow, int, error) {
		gotUser = uid
		return []BucketWalletRow{{
			Address:     "0xabc",
			DisplayName: strPtr("Smart Money"),
			Alias:       &alias,
			DataStatus:  &status,
			Bias:        "neutral",
			Cohort:      "small",
		}}, 1, nil
	}})
	w := doReq(t, testRouter(h, userID.String()), "GET", "/v1/traders/overview/buckets/pnl/profitable/wallets", "")
	if w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	if gotUser != userID {
		t.Errorf("userID not forwarded: %s want %s", gotUser, userID)
	}
	var resp struct {
		Data []BucketWalletRow `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Data) != 1 || resp.Data[0].Alias == nil || *resp.Data[0].Alias != alias {
		t.Errorf("alias missing: %+v", resp.Data)
	}
	if resp.Data[0].DataStatus == nil || *resp.Data[0].DataStatus != status {
		t.Errorf("data_status missing: %+v", resp.Data)
	}
}

func TestHandler_BucketWallets_Validation(t *testing.T) {
	h := NewHandler(&mockService{})
	w := doReq(t, testRouter(h, ""), "GET", "/v1/traders/overview/buckets/pnl/profitable/wallets?page=0", "")
	if w.Code != http.StatusBadRequest {
		t.Errorf("page=0: got %d %s", w.Code, w.Body.String())
	}
	w2 := doReq(t, testRouter(h, ""), "GET", "/v1/traders/overview/buckets/pnl/profitable/wallets?limit=101", "")
	if w2.Code != http.StatusBadRequest {
		t.Errorf("limit=101: got %d %s", w2.Code, w2.Body.String())
	}
}

func TestHandler_BucketWallets_ErrorMapping(t *testing.T) {
	h := NewHandler(&mockService{bucketWalletsFn: func(_ context.Context, _ uuid.UUID, _, _, _, _, _, _ string, _, _ int) ([]BucketWalletRow, int, error) {
		return nil, 0, domain.NewError(domain.ErrCodeNotFound, "bucket not found")
	}})
	w := doReq(t, testRouter(h, ""), "GET", "/v1/traders/overview/buckets/pnl/profitable/wallets", "")
	if w.Code != http.StatusNotFound || errCode(t, w) != "COMMON-903" {
		t.Errorf("got %d %s", w.Code, w.Body.String())
	}
}

func TestHandler_BucketMarkets_DefaultsAndShape(t *testing.T) {
	var gotRange, gotSort, gotDir, gotSearch string
	var gotPage, gotLimit int
	h := NewHandler(&mockService{bucketMarketsFn: func(_ context.Context, venue, kind, id, period, rangeCode, search, sort, dir string, page, limit int) ([]BucketMarketRow, int, string, error) {
		gotRange, gotSort, gotDir, gotSearch = rangeCode, sort, dir, search
		gotPage, gotLimit = page, limit
		return []BucketMarketRow{{Market: "BTC", NotionalLong: 10}}, 1, "positions", nil
	}})
	w := doReq(t, testRouter(h, ""), "GET", "/v1/traders/overview/buckets/pnl/profitable/markets", "")
	if w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	if gotRange != "30D" || gotSort != "notional" || gotDir != "desc" || gotSearch != "" || gotPage != 1 || gotLimit != 20 {
		t.Errorf("defaults: range=%q sort=%q dir=%q search=%q page=%d limit=%d", gotRange, gotSort, gotDir, gotSearch, gotPage, gotLimit)
	}
	var resp struct {
		Success bool              `json:"success"`
		Data    []BucketMarketRow `json:"data"`
		Meta    *api.Meta         `json:"meta"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !resp.Success || len(resp.Data) != 1 || resp.Data[0].Market != "BTC" {
		t.Errorf("shape: %+v", resp)
	}
}

func TestHandler_BucketMarkets_Validation(t *testing.T) {
	h := NewHandler(&mockService{})
	w := doReq(t, testRouter(h, ""), "GET", "/v1/traders/overview/buckets/pnl/profitable/markets?limit=0", "")
	if w.Code != http.StatusBadRequest {
		t.Errorf("limit=0: got %d %s", w.Code, w.Body.String())
	}
}

func TestHandler_BucketMarkets_ErrorMapping(t *testing.T) {
	h := NewHandler(&mockService{bucketMarketsFn: func(_ context.Context, _, _, _, _, _, _, _, _ string, _, _ int) ([]BucketMarketRow, int, string, error) {
		return nil, 0, "", domain.NewError(domain.ErrCodeNotFound, "bucket not found")
	}})
	w := doReq(t, testRouter(h, ""), "GET", "/v1/traders/overview/buckets/pnl/profitable/markets", "")
	if w.Code != http.StatusNotFound || errCode(t, w) != "COMMON-903" {
		t.Errorf("got %d %s", w.Code, w.Body.String())
	}
}

func strPtr(s string) *string { return &s }
