package strategybot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
)

const (
	testTenantID = "22222222-2222-2222-2222-222222222222"
	testUserID   = "11111111-1111-1111-1111-111111111111"
)

type mockService struct {
	createFn   func(ctx context.Context, ownerID, tenantID uuid.UUID, req CreateStrategyRequest) (*StrategyDetail, error)
	listFn     func(ctx context.Context, ownerID uuid.UUID, page, pageSize int) ([]*StrategySummary, int, error)
	getFn      func(ctx context.Context, ownerID, id uuid.UUID) (*StrategyDetail, error)
	updateFn   func(ctx context.Context, ownerID, id uuid.UUID, req UpdateStrategyRequest) (*StrategyDetail, error)
	deleteFn   func(ctx context.Context, ownerID, id uuid.UUID) error
	compileFn  func(ctx context.Context, ownerID, id uuid.UUID) (*ArtifactMeta, error)
	backtestFn func(ctx context.Context, ownerID, tenantID, strategyID uuid.UUID, req BacktestRequest) (*BacktestResult, error)
	getRunFn   func(ctx context.Context, ownerID, runID uuid.UUID) (*BacktestResult, error)

	startSessionFn func(ctx context.Context, ownerID, tenantID, strategyID uuid.UUID, req StartSessionRequest) (*SessionDetail, error)
	stopSessionFn  func(ctx context.Context, ownerID, strategyID uuid.UUID) (*SessionDetail, error)
	getSessionFn   func(ctx context.Context, ownerID, sessionID uuid.UUID) (*SessionDetail, error)
}

func (m *mockService) CreateStrategy(ctx context.Context, ownerID, tenantID uuid.UUID, req CreateStrategyRequest) (*StrategyDetail, error) {
	if m.createFn != nil {
		return m.createFn(ctx, ownerID, tenantID, req)
	}
	return &StrategyDetail{ID: uuid.New(), TenantID: tenantID, Name: req.Name, Symbol: req.Symbol, Source: req.Source, Params: req.Params, Status: StatusDraft, Mode: ModePaper, CreatedBy: ownerID}, nil
}

func (m *mockService) ListStrategies(ctx context.Context, ownerID uuid.UUID, page, pageSize int) ([]*StrategySummary, int, error) {
	if m.listFn != nil {
		return m.listFn(ctx, ownerID, page, pageSize)
	}
	return []*StrategySummary{}, 0, nil
}

func (m *mockService) GetStrategy(ctx context.Context, ownerID, id uuid.UUID) (*StrategyDetail, error) {
	if m.getFn != nil {
		return m.getFn(ctx, ownerID, id)
	}
	return &StrategyDetail{ID: id, CreatedBy: ownerID}, nil
}

func (m *mockService) UpdateStrategy(ctx context.Context, ownerID, id uuid.UUID, req UpdateStrategyRequest) (*StrategyDetail, error) {
	if m.updateFn != nil {
		return m.updateFn(ctx, ownerID, id, req)
	}
	return &StrategyDetail{ID: id, CreatedBy: ownerID}, nil
}

func (m *mockService) DeleteStrategy(ctx context.Context, ownerID, id uuid.UUID) error {
	if m.deleteFn != nil {
		return m.deleteFn(ctx, ownerID, id)
	}
	return nil
}

func (m *mockService) CompileStrategy(ctx context.Context, ownerID, id uuid.UUID) (*ArtifactMeta, error) {
	if m.compileFn != nil {
		return m.compileFn(ctx, ownerID, id)
	}
	return &ArtifactMeta{ID: uuid.New(), StrategyID: id, SHA256: strings.Repeat("a", 64), CompilerVersion: "0.28.21", SchemaVersion: 1}, nil
}

func (m *mockService) RunBacktest(ctx context.Context, ownerID, tenantID, strategyID uuid.UUID, req BacktestRequest) (*BacktestResult, error) {
	if m.backtestFn != nil {
		return m.backtestFn(ctx, ownerID, tenantID, strategyID, req)
	}
	return &BacktestResult{RunID: uuid.New(), Status: RunStatusCompleted}, nil
}

func (m *mockService) GetBacktest(ctx context.Context, ownerID, runID uuid.UUID) (*BacktestResult, error) {
	if m.getRunFn != nil {
		return m.getRunFn(ctx, ownerID, runID)
	}
	return &BacktestResult{RunID: runID, Status: RunStatusCompleted}, nil
}

func (m *mockService) StartSession(ctx context.Context, ownerID, tenantID, strategyID uuid.UUID, req StartSessionRequest) (*SessionDetail, error) {
	if m.startSessionFn != nil {
		return m.startSessionFn(ctx, ownerID, tenantID, strategyID, req)
	}
	return &SessionDetail{ID: uuid.New(), StrategyID: strategyID, TenantID: tenantID, Mode: req.Mode, Status: "RUNNING"}, nil
}

func (m *mockService) StopSession(ctx context.Context, ownerID, strategyID uuid.UUID) (*SessionDetail, error) {
	if m.stopSessionFn != nil {
		return m.stopSessionFn(ctx, ownerID, strategyID)
	}
	return &SessionDetail{ID: uuid.New(), StrategyID: strategyID, Status: "STOPPED"}, nil
}

func (m *mockService) GetSession(ctx context.Context, ownerID, sessionID uuid.UUID) (*SessionDetail, error) {
	if m.getSessionFn != nil {
		return m.getSessionFn(ctx, ownerID, sessionID)
	}
	return &SessionDetail{ID: sessionID, Status: "RUNNING"}, nil
}

func authContext(tenantID, userID string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if tenantID != "" {
			c.Set("tenant_id", tenantID)
		}
		if userID != "" {
			c.Set("user_id", userID)
		}
		c.Next()
	}
}

func newTestRouter(svc ServiceAPI, withAuth bool, tenantID, userID string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	h := NewHandler(svc)
	grp := r.Group("/v1")
	if withAuth {
		h.RegisterRoutes(grp, authContext(tenantID, userID))
	} else {
		h.RegisterRoutes(grp)
	}
	return r
}

func doJSON(t *testing.T, r *gin.Engine, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		buf.Write(raw)
	}
	req := httptest.NewRequest(method, path, &buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func decodeEnvelope(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode body %q: %v", w.Body.String(), err)
	}
	return out
}

func errorCode(t *testing.T, body map[string]any) (string, string) {
	t.Helper()
	errObj, ok := body["error"].(map[string]any)
	if !ok {
		t.Fatalf("missing error object: %v", body)
	}
	code, _ := errObj["code"].(string)
	msg, _ := errObj["message"].(string)
	return code, msg
}

func TestHandler_RegisterRoutes_MountsAllP1Endpoints(t *testing.T) {
	r := newTestRouter(&mockService{}, true, testTenantID, testUserID)
	want := map[string]bool{
		"POST /v1/bot/strategies":              false,
		"GET /v1/bot/strategies":               false,
		"GET /v1/bot/strategies/:id":           false,
		"PUT /v1/bot/strategies/:id":           false,
		"DELETE /v1/bot/strategies/:id":        false,
		"POST /v1/bot/strategies/:id/compile":  false,
		"POST /v1/bot/strategies/:id/backtest": false,
		"POST /v1/bot/strategies/:id/start":    false,
		"POST /v1/bot/strategies/:id/stop":     false,
		"GET /v1/bot/backtests/:id":            false,
		"GET /v1/bot/sessions/:id":             false,
	}
	for _, ri := range r.Routes() {
		key := ri.Method + " " + ri.Path
		if _, ok := want[key]; ok {
			want[key] = true
		}
	}
	for k, seen := range want {
		if !seen {
			t.Errorf("missing route %s", k)
		}
	}
}

func TestHandler_CreateStrategy_Success(t *testing.T) {
	var gotOwner, gotTenant uuid.UUID
	svc := &mockService{createFn: func(_ context.Context, ownerID, tenantID uuid.UUID, req CreateStrategyRequest) (*StrategyDetail, error) {
		gotOwner, gotTenant = ownerID, tenantID
		return &StrategyDetail{
			ID: uuid.New(), TenantID: tenantID, Name: req.Name, Symbol: req.Symbol,
			Source: req.Source, Params: req.Params, Status: StatusDraft, Mode: ModePaper, CreatedBy: ownerID,
		}, nil
	}}
	r := newTestRouter(svc, true, testTenantID, testUserID)
	w := doJSON(t, r, "POST", "/v1/bot/strategies", map[string]any{
		"name": "SMA Cross", "symbol": "BTCUSDT", "source": "export function on_init(): i32 { return 0; }",
		"params": map[string]float64{"qty": 0.1},
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if gotOwner.String() != testUserID || gotTenant.String() != testTenantID {
		t.Fatalf("owner/tenant not forwarded: %s/%s", gotOwner, gotTenant)
	}
	body := decodeEnvelope(t, w)
	if body["success"] != true {
		t.Fatalf("success=%v", body["success"])
	}
	data := body["data"].(map[string]any)
	if data["name"] != "SMA Cross" || data["status"] != StatusDraft || data["mode"] != ModePaper {
		t.Fatalf("data=%v", data)
	}
}

func TestHandler_CreateStrategy_InvalidBody(t *testing.T) {
	r := newTestRouter(&mockService{}, true, testTenantID, testUserID)
	w := doJSON(t, r, "POST", "/v1/bot/strategies", map[string]any{"symbol": "BTCUSDT", "source": "x"})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status=%d want 400 body=%s", w.Code, w.Body.String())
	}
	code, _ := errorCode(t, decodeEnvelope(t, w))
	if code != string(domain.ErrCodeValidation) {
		t.Fatalf("code=%q want %s", code, domain.ErrCodeValidation)
	}
	req := httptest.NewRequest("POST", "/v1/bot/strategies", strings.NewReader("{bad"))
	req.Header.Set("Content-Type", "application/json")
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req)
	if w2.Code != http.StatusBadRequest {
		t.Fatalf("malformed json status=%d", w2.Code)
	}
}

func TestHandler_AuthMissingOrInvalid(t *testing.T) {
	r := newTestRouter(&mockService{}, false, "", "")
	w := doJSON(t, r, "GET", "/v1/bot/strategies", nil)
	if w.Code != http.StatusForbidden {
		t.Fatalf("missing auth status=%d want 403 body=%s", w.Code, w.Body.String())
	}
	code, _ := errorCode(t, decodeEnvelope(t, w))
	if code != string(domain.ErrCodeAuthForbidden) {
		t.Fatalf("code=%q", code)
	}

	// JWT without tenant claim (self-registered users) succeeds; owner
	// scoping uses user_id only.
	noTenant := newTestRouter(&mockService{}, true, "", testUserID)
	w = doJSON(t, noTenant, "GET", "/v1/bot/strategies", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("jwt without tenant status=%d want 200 body=%s", w.Code, w.Body.String())
	}
	if arr, ok := decodeEnvelope(t, w)["data"].([]any); !ok || len(arr) != 0 {
		t.Fatalf("jwt without tenant should return []: %v", w.Body.String())
	}
	badTenant := newTestRouter(&mockService{}, true, "not-a-uuid", testUserID)
	w = doJSON(t, badTenant, "GET", "/v1/bot/strategies", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("invalid tenant claim should be ignored, status=%d", w.Code)
	}

	badUser := newTestRouter(&mockService{}, true, testTenantID, "not-a-uuid")
	w = doJSON(t, badUser, "POST", "/v1/bot/strategies", map[string]any{"name": "a", "symbol": "BTCUSDT", "source": "x"})
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("bad user status=%d want 401 body=%s", w.Code, w.Body.String())
	}
}

func TestHandler_ListStrategies_Pagination(t *testing.T) {
	var gotPage, gotPageSize int
	svc := &mockService{listFn: func(_ context.Context, tenantID uuid.UUID, page, pageSize int) ([]*StrategySummary, int, error) {
		gotPage, gotPageSize = page, pageSize
		return []*StrategySummary{{ID: uuid.New()}, {ID: uuid.New()}}, 12, nil
	}}
	r := newTestRouter(svc, true, testTenantID, testUserID)
	w := doJSON(t, r, "GET", "/v1/bot/strategies?page=2&page_size=5", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if gotPage != 2 || gotPageSize != 5 {
		t.Fatalf("page=%d size=%d want 2/5", gotPage, gotPageSize)
	}
	body := decodeEnvelope(t, w)
	meta := body["meta"].(map[string]any)
	if meta["total"].(float64) != 12 || meta["page"].(float64) != 2 || meta["total_pages"].(float64) != 3 || meta["has_more"] != true {
		t.Fatalf("meta=%v", meta)
	}
	if items := body["data"].([]any); len(items) != 2 {
		t.Fatalf("items=%d", len(items))
	}
}

func TestHandler_GetStrategy_ErrorsAndSuccess(t *testing.T) {
	id := uuid.New()
	r := newTestRouter(&mockService{}, true, testTenantID, testUserID)
	if w := doJSON(t, r, "GET", "/v1/bot/strategies/not-a-uuid", nil); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid id status=%d", w.Code)
	}
	notFound := &mockService{getFn: func(context.Context, uuid.UUID, uuid.UUID) (*StrategyDetail, error) {
		return nil, domain.NewError(domain.ErrCodeNotFound, "strategy not found")
	}}
	w := doJSON(t, newTestRouter(notFound, true, testTenantID, testUserID), "GET", "/v1/bot/strategies/"+id.String(), nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("not found status=%d body=%s", w.Code, w.Body.String())
	}
	ok := &mockService{getFn: func(_ context.Context, tenantID, gotID uuid.UUID) (*StrategyDetail, error) {
		if gotID != id {
			t.Fatalf("id not forwarded")
		}
		return &StrategyDetail{ID: id, TenantID: tenantID, Artifact: &ArtifactMeta{SHA256: strings.Repeat("b", 64)}}, nil
	}}
	w = doJSON(t, newTestRouter(ok, true, testTenantID, testUserID), "GET", "/v1/bot/strategies/"+id.String(), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("success status=%d", w.Code)
	}
	body := decodeEnvelope(t, w)
	data := body["data"].(map[string]any)
	if data["artifact"].(map[string]any)["sha256"] != strings.Repeat("b", 64) {
		t.Fatalf("artifact meta missing: %v", data)
	}
}

func TestHandler_UpdateStrategy(t *testing.T) {
	id := uuid.New()
	var gotReq UpdateStrategyRequest
	svc := &mockService{updateFn: func(_ context.Context, _ uuid.UUID, gotID uuid.UUID, req UpdateStrategyRequest) (*StrategyDetail, error) {
		if gotID != id {
			t.Fatalf("id mismatch")
		}
		gotReq = req
		if req.Source != nil && *req.Source == "bad" {
			return nil, domain.NewError(domain.ErrCodeValidation, "source must not be empty")
		}
		return &StrategyDetail{ID: id, Status: StatusDraft}, nil
	}}
	r := newTestRouter(svc, true, testTenantID, testUserID)
	w := doJSON(t, r, "PUT", "/v1/bot/strategies/"+id.String(), map[string]any{"name": "renamed"})
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if gotReq.Name == nil || *gotReq.Name != "renamed" {
		t.Fatalf("request not decoded: %+v", gotReq)
	}
	w = doJSON(t, r, "PUT", "/v1/bot/strategies/"+id.String(), map[string]any{"source": "bad"})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("validation error status=%d", w.Code)
	}
	if w := doJSON(t, r, "PUT", "/v1/bot/strategies/bad", map[string]any{"name": "x"}); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid id status=%d", w.Code)
	}
}

func TestHandler_DeleteStrategy(t *testing.T) {
	id := uuid.New()
	var deleted uuid.UUID
	svc := &mockService{deleteFn: func(_ context.Context, _ uuid.UUID, got uuid.UUID) error {
		deleted = got
		return nil
	}}
	r := newTestRouter(svc, true, testTenantID, testUserID)
	w := doJSON(t, r, "DELETE", "/v1/bot/strategies/"+id.String(), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if deleted != id {
		t.Fatalf("delete id not forwarded")
	}
	body := decodeEnvelope(t, w)
	if body["data"].(map[string]any)["message"] != "strategy deleted" {
		t.Fatalf("body=%v", body)
	}
	notFound := &mockService{deleteFn: func(context.Context, uuid.UUID, uuid.UUID) error {
		return domain.NewError(domain.ErrCodeNotFound, "strategy not found")
	}}
	if w := doJSON(t, newTestRouter(notFound, true, testTenantID, testUserID), "DELETE", "/v1/bot/strategies/"+id.String(), nil); w.Code != http.StatusNotFound {
		t.Fatalf("not found status=%d", w.Code)
	}
}

func TestHandler_CompileStrategy(t *testing.T) {
	id := uuid.New()
	var compiled uuid.UUID
	svc := &mockService{compileFn: func(_ context.Context, _ uuid.UUID, got uuid.UUID) (*ArtifactMeta, error) {
		compiled = got
		return &ArtifactMeta{ID: uuid.New(), StrategyID: got, SHA256: strings.Repeat("c", 64), CompilerVersion: "0.28.21", SchemaVersion: 1}, nil
	}}
	r := newTestRouter(svc, true, testTenantID, testUserID)
	w := doJSON(t, r, "POST", "/v1/bot/strategies/"+id.String()+"/compile", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if compiled != id {
		t.Fatalf("compile id not forwarded")
	}
	data := decodeEnvelope(t, w)["data"].(map[string]any)
	if data["sha256"] != strings.Repeat("c", 64) || data["compiler_version"] != "0.28.21" || data["schema_version"].(float64) != 1 {
		t.Fatalf("artifact meta=%v", data)
	}

	failSvc := &mockService{compileFn: func(context.Context, uuid.UUID, uuid.UUID) (*ArtifactMeta, error) {
		return nil, domain.NewError(domain.ErrCodeBotCompileFailed, "compile failed: ERROR TS2304 in strategy.ts(3,10)")
	}}
	w = doJSON(t, newTestRouter(failSvc, true, testTenantID, testUserID), "POST", "/v1/bot/strategies/"+id.String()+"/compile", nil)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("compile failed status=%d want 422", w.Code)
	}
	code, msg := errorCode(t, decodeEnvelope(t, w))
	if code != string(domain.ErrCodeBotCompileFailed) || !strings.Contains(msg, "strategy.ts(3,10)") {
		t.Fatalf("code=%q msg=%q", code, msg)
	}

	unavailable := &mockService{compileFn: func(context.Context, uuid.UUID, uuid.UUID) (*ArtifactMeta, error) {
		return nil, domain.NewError(domain.ErrCodeBotCompileBackendUnavailable, "compile_backend_unavailable: node not found")
	}}
	w = doJSON(t, newTestRouter(unavailable, true, testTenantID, testUserID), "POST", "/v1/bot/strategies/"+id.String()+"/compile", nil)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("backend unavailable status=%d want 503", w.Code)
	}
}

func TestHandler_RunBacktest(t *testing.T) {
	id := uuid.New()
	var gotReq BacktestRequest
	var gotOwner, gotTenant, gotStrategy uuid.UUID
	runID := uuid.New()
	svc := &mockService{backtestFn: func(_ context.Context, ownerID, tenantID, strategyID uuid.UUID, req BacktestRequest) (*BacktestResult, error) {
		gotOwner, gotTenant, gotStrategy, gotReq = ownerID, tenantID, strategyID, req
		if req.Symbol == "NODATA" {
			return nil, domain.NewError(domain.ErrCodeBotDataUnavailable, "no OHLCV data for symbol NODATA timeframe 1h in requested range")
		}
		return &BacktestResult{
			RunID:   runID,
			Status:  RunStatusCompleted,
			Metrics: BacktestMetrics{TotalReturn: 0.5, TradeCount: 2},
			Equity:  []BacktestEquityPoint{{TS: time.Unix(1700000000, 0).UTC(), Equity: 10000}},
			Trades:  []BacktestTrade{{Seq: 1, Side: "buy", Qty: 0.1, Price: 100}},
		}, nil
	}}
	r := newTestRouter(svc, true, testTenantID, testUserID)
	body := map[string]any{
		"strategy_id":    id.String(),
		"venue_id":       uuid.New().String(),
		"instrument_id":  uuid.New().String(),
		"symbol":         "BTCUSDT",
		"timeframe":      "1h",
		"from":           "2023-11-14T00:00:00Z",
		"to":             "2023-11-20T00:00:00Z",
		"initial_equity": 10000,
		"fee_model":      "venue",
		"slippage_model": "bps",
		"slippage_bps":   5,
	}
	w := doJSON(t, r, "POST", "/v1/bot/strategies/"+id.String()+"/backtest", body)
	if w.Code != http.StatusCreated {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if gotOwner.String() != testUserID || gotTenant.String() != testTenantID || gotStrategy != id {
		t.Fatalf("context not forwarded: %s/%s/%s", gotOwner, gotTenant, gotStrategy)
	}
	if gotReq.Symbol != "BTCUSDT" || gotReq.Timeframe != "1h" || gotReq.InitialEquity != 10000 || gotReq.SlippageBps == nil || *gotReq.SlippageBps != 5 {
		t.Fatalf("request not decoded: %+v", gotReq)
	}
	data := decodeEnvelope(t, w)["data"].(map[string]any)
	if data["run_id"] != runID.String() || data["status"] != RunStatusCompleted {
		t.Fatalf("result=%v", data)
	}
	if data["metrics"].(map[string]any)["trade_count"].(float64) != 2 {
		t.Fatalf("metrics=%v", data["metrics"])
	}
	if len(data["equity"].([]any)) != 1 || len(data["trades"].([]any)) != 1 {
		t.Fatalf("result arrays missing: %v", data)
	}

	noData := body
	noData["symbol"] = "NODATA"
	w = doJSON(t, r, "POST", "/v1/bot/strategies/"+id.String()+"/backtest", noData)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("no data status=%d want 422 body=%s", w.Code, w.Body.String())
	}
	code, msg := errorCode(t, decodeEnvelope(t, w))
	if code != string(domain.ErrCodeBotDataUnavailable) || !strings.Contains(msg, "no OHLCV data") {
		t.Fatalf("code=%q msg=%q", code, msg)
	}

	if w := doJSON(t, r, "POST", "/v1/bot/strategies/not-a-uuid/backtest", body); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid id status=%d", w.Code)
	}
}

func TestHandler_RunBacktest_InvalidJSON(t *testing.T) {
	id := uuid.New()
	r := newTestRouter(&mockService{}, true, testTenantID, testUserID)
	req := httptest.NewRequest("POST", "/v1/bot/strategies/"+id.String()+"/backtest", strings.NewReader("{bad"))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status=%d", w.Code)
	}
}

func TestHandler_RunBacktest_ArtifactErrors(t *testing.T) {
	id := uuid.New()
	for _, tc := range []struct {
		code   domain.ErrorCode
		status int
	}{
		{domain.ErrCodeBotArtifactMissing, http.StatusUnprocessableEntity},
		{domain.ErrCodeBotArtifactIntegrity, http.StatusUnprocessableEntity},
		{domain.ErrCodeBotBacktestFailed, http.StatusUnprocessableEntity},
		{domain.ErrCodeBotRangeTooLarge, http.StatusUnprocessableEntity},
	} {
		svc := &mockService{backtestFn: func(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, BacktestRequest) (*BacktestResult, error) {
			return nil, errors.New("unexpected")
		}}
		svc.backtestFn = func(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, BacktestRequest) (*BacktestResult, error) {
			return nil, domain.NewError(tc.code, "bot error")
		}
		w := doJSON(t, newTestRouter(svc, true, testTenantID, testUserID), "POST", "/v1/bot/strategies/"+id.String()+"/backtest", map[string]any{})
		if w.Code != tc.status {
			t.Fatalf("%s status=%d want %d", tc.code, w.Code, tc.status)
		}
	}
}

func TestHandler_GetBacktest(t *testing.T) {
	runID := uuid.New()
	svc := &mockService{getRunFn: func(_ context.Context, _ uuid.UUID, got uuid.UUID) (*BacktestResult, error) {
		if got != runID {
			t.Fatalf("run id not forwarded")
		}
		return &BacktestResult{
			RunID:   got,
			Status:  RunStatusCompleted,
			Metrics: BacktestMetrics{TotalReturn: 0.1, WinRate: 0.5, ProfitFactor: 1.5, MaxDrawdown: 0.05, Sharpe: 1.2, TradeCount: 4},
			Equity:  []BacktestEquityPoint{{TS: time.Unix(1700000000, 0).UTC(), Equity: 11000}},
			Trades:  []BacktestTrade{{Seq: 1}},
		}, nil
	}}
	r := newTestRouter(svc, true, testTenantID, testUserID)
	w := doJSON(t, r, "GET", "/v1/bot/backtests/"+runID.String(), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	data := decodeEnvelope(t, w)["data"].(map[string]any)
	metrics := data["metrics"].(map[string]any)
	for _, k := range []string{"total_return", "win_rate", "profit_factor", "max_drawdown", "sharpe", "trade_count"} {
		if _, ok := metrics[k]; !ok {
			t.Fatalf("metrics missing %q: %v", k, metrics)
		}
	}
	if w := doJSON(t, r, "GET", "/v1/bot/backtests/nope", nil); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid id status=%d", w.Code)
	}
	notFound := &mockService{getRunFn: func(context.Context, uuid.UUID, uuid.UUID) (*BacktestResult, error) {
		return nil, domain.NewError(domain.ErrCodeNotFound, "backtest not found")
	}}
	if w := doJSON(t, newTestRouter(notFound, true, testTenantID, testUserID), "GET", "/v1/bot/backtests/"+runID.String(), nil); w.Code != http.StatusNotFound {
		t.Fatalf("not found status=%d", w.Code)
	}
}

func TestHandler_StartStopGetSession(t *testing.T) {
	strategyID := uuid.New()
	sessionID := uuid.New()
	var gotOwner, gotTenant, gotStrategy uuid.UUID
	var gotReq StartSessionRequest
	svc := &mockService{
		startSessionFn: func(_ context.Context, ownerID, tenantID, sid uuid.UUID, req StartSessionRequest) (*SessionDetail, error) {
			gotOwner, gotTenant, gotStrategy, gotReq = ownerID, tenantID, sid, req
			return &SessionDetail{
				ID: sessionID, StrategyID: sid, TenantID: tenantID, Mode: req.Mode, Status: "RUNNING",
				Checkpoint: &SessionCheckpointInfo{SchemaVersion: 1, EventCursor: 1},
			}, nil
		},
		stopSessionFn: func(_ context.Context, tenantID, sid uuid.UUID) (*SessionDetail, error) {
			if sid != strategyID {
				t.Fatalf("stop strategy id mismatch")
			}
			return &SessionDetail{ID: sessionID, StrategyID: sid, TenantID: tenantID, Status: "STOPPED"}, nil
		},
		getSessionFn: func(_ context.Context, tenantID, sid uuid.UUID) (*SessionDetail, error) {
			if sid != sessionID {
				t.Fatalf("get session id mismatch")
			}
			return &SessionDetail{
				ID: sid, TenantID: tenantID, Status: "RUNNING",
				Checkpoint: &SessionCheckpointInfo{SchemaVersion: 1, EventCursor: 2},
				Account:    &SessionAccountInfo{PositionQty: 0.25, Equity: 100001},
			}, nil
		},
	}
	r := newTestRouter(svc, true, testTenantID, testUserID)
	venueID, instrumentID, accountID := uuid.New(), uuid.New(), uuid.New()
	w := doJSON(t, r, "POST", "/v1/bot/strategies/"+strategyID.String()+"/start", map[string]any{
		"mode": "LIVE_AUTO", "venue_id": venueID, "instrument_id": instrumentID, "venue_account_id": accountID,
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("start status=%d body=%s", w.Code, w.Body.String())
	}
	if gotOwner.String() != testUserID || gotTenant.String() != testTenantID || gotStrategy != strategyID {
		t.Fatalf("context not forwarded: %s/%s/%s", gotOwner, gotTenant, gotStrategy)
	}
	if gotReq.Mode != "LIVE_AUTO" || gotReq.VenueID != venueID || gotReq.InstrumentID != instrumentID || gotReq.VenueAccountID == nil || *gotReq.VenueAccountID != accountID {
		t.Fatalf("start request not decoded: %+v", gotReq)
	}
	data := decodeEnvelope(t, w)["data"].(map[string]any)
	if data["id"] != sessionID.String() || data["status"] != "RUNNING" {
		t.Fatalf("start data=%v", data)
	}

	w = doJSON(t, r, "POST", "/v1/bot/strategies/"+strategyID.String()+"/stop", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("stop status=%d body=%s", w.Code, w.Body.String())
	}
	if got := decodeEnvelope(t, w)["data"].(map[string]any); got["status"] != "STOPPED" {
		t.Fatalf("stop data=%v", got)
	}

	w = doJSON(t, r, "GET", "/v1/bot/sessions/"+sessionID.String(), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("get session status=%d body=%s", w.Code, w.Body.String())
	}
	got := decodeEnvelope(t, w)["data"].(map[string]any)
	ckpt := got["checkpoint"].(map[string]any)
	if ckpt["event_cursor"].(float64) != 2 || got["account"].(map[string]any)["position_qty"].(float64) != 0.25 {
		t.Fatalf("get session data=%v", got)
	}

	if w := doJSON(t, r, "POST", "/v1/bot/strategies/not-a-uuid/start", map[string]any{"mode": "PAPER"}); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid strategy id status=%d", w.Code)
	}
	if w := doJSON(t, r, "POST", "/v1/bot/strategies/"+strategyID.String()+"/start", map[string]any{"venue_id": venueID}); w.Code != http.StatusBadRequest {
		t.Fatalf("missing mode bind status=%d", w.Code)
	}
	if w := doJSON(t, r, "POST", "/v1/bot/strategies/not-a-uuid/stop", nil); w.Code != http.StatusBadRequest {
		t.Fatalf("stop invalid id status=%d", w.Code)
	}
	if w := doJSON(t, r, "GET", "/v1/bot/sessions/bad", nil); w.Code != http.StatusBadRequest {
		t.Fatalf("get invalid session id status=%d", w.Code)
	}

	conflict := &mockService{stopSessionFn: func(context.Context, uuid.UUID, uuid.UUID) (*SessionDetail, error) {
		return nil, domain.NewError(domain.ErrCodeConflict, "session is not running")
	}}
	w = doJSON(t, newTestRouter(conflict, true, testTenantID, testUserID), "POST", "/v1/bot/strategies/"+strategyID.String()+"/stop", nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("conflict stop status=%d want 409", w.Code)
	}
	notFound := &mockService{getSessionFn: func(context.Context, uuid.UUID, uuid.UUID) (*SessionDetail, error) {
		return nil, domain.NewError(domain.ErrCodeNotFound, "session not found")
	}}
	w = doJSON(t, newTestRouter(notFound, true, testTenantID, testUserID), "GET", "/v1/bot/sessions/"+sessionID.String(), nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("notfound session status=%d want 404", w.Code)
	}
	reconFail := &mockService{startSessionFn: func(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, StartSessionRequest) (*SessionDetail, error) {
		return nil, domain.NewError(domain.ErrCodeBotReconciliationFailed, "reconciliation failed: position mismatch")
	}}
	w = doJSON(t, newTestRouter(reconFail, true, testTenantID, testUserID), "POST", "/v1/bot/strategies/"+strategyID.String()+"/start", map[string]any{
		"mode": "LIVE_MANUAL", "venue_id": venueID, "instrument_id": instrumentID, "venue_account_id": accountID,
	})
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("recon failure status=%d want 422", w.Code)
	}
	code, msg := errorCode(t, decodeEnvelope(t, w))
	if code != string(domain.ErrCodeBotReconciliationFailed) || !strings.Contains(msg, "reconciliation failed") {
		t.Fatalf("recon error code=%q msg=%q", code, msg)
	}
}
