//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/qwerty7415963/go_be_arbitrage/internal/auth"
	"github.com/qwerty7415963/go_be_arbitrage/internal/config"
	"github.com/qwerty7415963/go_be_arbitrage/internal/httpserver/middleware"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot"
	strategybotcompile "github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/compile"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/data"
)

type sbotFixture struct {
	Symbol    string `json:"symbol"`
	Timeframe string `json:"timeframe"`
	Candles   []struct {
		TS int64   `json:"ts"`
		O  float64 `json:"o"`
		H  float64 `json:"h"`
		L  float64 `json:"l"`
		C  float64 `json:"c"`
		V  float64 `json:"v"`
	} `json:"candles"`
}

type sbotSuite struct {
	pool         *pgxpool.Pool
	router       *gin.Engine
	tenantID     uuid.UUID
	userID       uuid.UUID
	tenantB      uuid.UUID
	venueID      uuid.UUID
	instrumentID uuid.UUID
	token        string
	tokenB       string
	fixture      sbotFixture
}

func sbotReadTestdata(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("internal/strategybot/testdata/" + name)
	if err != nil {
		t.Fatalf("read testdata %s: %v", name, err)
	}
	return b
}

func setupSbotSuite(t *testing.T) *sbotSuite {
	t.Helper()
	dbHost := os.Getenv("ARBITRAGE_DB_HOST")
	if dbHost == "" {
		dbHost = "localhost"
	}
	dbPort := os.Getenv("ARBITRAGE_DB_PORT")
	if dbPort == "" {
		dbPort = "5433"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, fmt.Sprintf("postgres://test:test@%s:%s/arbitrage_test?sslmode=disable", dbHost, dbPort))
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Fatalf("ping: %v", err)
	}

	run := time.Now().UnixNano()
	s := &sbotSuite{pool: pool, tenantID: uuid.New(), userID: uuid.New(), tenantB: uuid.New()}
	userB := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO tenants (id, name) VALUES ($1, $2), ($3, $4)`,
		s.tenantID, fmt.Sprintf("sbot-e2e-%d", run), s.tenantB, fmt.Sprintf("sbot-e2e-b-%d", run)); err != nil {
		pool.Close()
		t.Fatalf("tenant: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, tenant_id, email, password_hash) VALUES ($1, $2, $3, 'x'), ($4, $5, $6, 'x')`,
		s.userID, s.tenantID, fmt.Sprintf("sbot-e2e-%d@test.com", run),
		userB, s.tenantB, fmt.Sprintf("sbot-e2e-b-%d@test.com", run)); err != nil {
		pool.Close()
		t.Fatalf("user: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO venues (code, name, venue_type) VALUES ($1, 'Sbot E2E Venue', 'CEX') RETURNING id`,
		fmt.Sprintf("sbot-e2e-%d", run)).Scan(&s.venueID); err != nil {
		pool.Close()
		t.Fatalf("venue: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO instruments (canonical_symbol, base_asset, quote_asset, instrument_type, price_tick, quantity_step)
		VALUES ($1, 'BTC', 'USDT', 'PERP', '0.1', '0.001') RETURNING id`,
		fmt.Sprintf("SBOTE2E-%d", run)).Scan(&s.instrumentID); err != nil {
		pool.Close()
		t.Fatalf("instrument: %v", err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = pool.Exec(bg, `DELETE FROM strategy_bots WHERE tenant_id IN ($1, $2)`, s.tenantID, s.tenantB)
		_, _ = pool.Exec(bg, `DELETE FROM instrument_liquidity WHERE venue_id = $1`, s.venueID)
		_, _ = pool.Exec(bg, `DELETE FROM venue_fee_schedule WHERE venue_id = $1`, s.venueID)
		_, _ = pool.Exec(bg, `DELETE FROM ohlcv WHERE venue_id = $1`, s.venueID)
		_, _ = pool.Exec(bg, `DELETE FROM instruments WHERE id = $1`, s.instrumentID)
		_, _ = pool.Exec(bg, `DELETE FROM venues WHERE id = $1`, s.venueID)
		_, _ = pool.Exec(bg, `DELETE FROM users WHERE id IN ($1, $2)`, s.userID, userB)
		_, _ = pool.Exec(bg, `DELETE FROM tenants WHERE id IN ($1, $2)`, s.tenantID, s.tenantB)
		pool.Close()
	})

	if err := json.Unmarshal(sbotReadTestdata(t, "ohlcv_btcusdt_1h.json"), &s.fixture); err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	rows := make([]data.OHLCV, len(s.fixture.Candles))
	for i, c := range s.fixture.Candles {
		rows[i] = data.OHLCV{
			VenueID: s.venueID, Symbol: s.fixture.Symbol, Timeframe: s.fixture.Timeframe,
			TS: time.UnixMilli(c.TS).UTC(), O: c.O, H: c.H, L: c.L, C: c.C, V: c.V,
		}
	}
	if _, err := data.NewRepository(pool).Upsert(ctx, rows); err != nil {
		t.Fatalf("seed ohlcv: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO venue_fee_schedule (venue_id, taker_bps, maker_bps) VALUES ($1, 5, 2)`, s.venueID); err != nil {
		t.Fatalf("seed fee schedule: %v", err)
	}

	authService := auth.NewService(&config.AuthConfig{
		JWTSecret:         "sbot-e2e-secret",
		JWTExpiration:     15 * time.Minute,
		RefreshExpiration: time.Hour,
	}, auth.NewRepository(pool))
	if s.token, err = authService.GenerateAccessToken(s.userID.String(), s.tenantID.String(), "user"); err != nil {
		t.Fatalf("token: %v", err)
	}
	if s.tokenB, err = authService.GenerateAccessToken(userB.String(), s.tenantB.String(), "user"); err != nil {
		t.Fatalf("tokenB: %v", err)
	}

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(gin.Recovery())
	v1 := router.Group("/v1")
	authHandler := auth.NewHandler(authService)
	v1.POST("/auth/register", authHandler.Register)
	handler := strategybot.NewHandler(strategybot.NewService(strategybot.NewRepository(pool), strategybotcompile.NewNodeCompiler()))
	handler.RegisterRoutes(v1, middleware.JWT(authService))
	s.router = router
	return s
}

func (s *sbotSuite) do(t *testing.T, method, path, token string, body any) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		buf.Write(raw)
	}
	req := httptest.NewRequest(method, path, &buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	s.router.ServeHTTP(w, req)
	var env map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &env)
	return w.Code, env
}

func sbotErrCode(env map[string]any) string {
	errObj, ok := env["error"].(map[string]any)
	if !ok {
		return ""
	}
	code, _ := errObj["code"].(string)
	return code
}

func sbotData(t *testing.T, env map[string]any) map[string]any {
	t.Helper()
	dataObj, ok := env["data"].(map[string]any)
	if !ok {
		t.Fatalf("missing data object: %v", env)
	}
	return dataObj
}

func (s *sbotSuite) backtestBody(strategyID string, symbol string) map[string]any {
	from := time.UnixMilli(s.fixture.Candles[0].TS).UTC().Format(time.RFC3339)
	to := time.UnixMilli(s.fixture.Candles[len(s.fixture.Candles)-1].TS).UTC().Format(time.RFC3339)
	return map[string]any{
		"strategy_id":    strategyID,
		"venue_id":       s.venueID.String(),
		"instrument_id":  s.instrumentID.String(),
		"symbol":         symbol,
		"timeframe":      s.fixture.Timeframe,
		"from":           from,
		"to":             to,
		"initial_equity": 10000,
		"fee_model":      "venue",
		"slippage_model": "bps",
		"slippage_bps":   5,
	}
}

func TestE2E_StrategyBot_CreateCompileBacktestGet(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping e2e test")
	}
	s := setupSbotSuite(t)
	source := string(sbotReadTestdata(t, "sma_cross.asc"))

	status, env := s.do(t, "POST", "/v1/bot/strategies", s.token, map[string]any{
		"name": "SMA E2E", "symbol": s.fixture.Symbol, "source": source,
		"params": map[string]float64{"qty": 0.1},
	})
	if status != http.StatusCreated {
		t.Fatalf("create status=%d env=%v", status, env)
	}
	created := sbotData(t, env)
	strategyID := created["id"].(string)
	if created["status"] != "DRAFT" || created["artifact"] != nil {
		t.Fatalf("created=%v", created)
	}

	status, env = s.do(t, "GET", "/v1/bot/strategies", s.token, nil)
	if status != http.StatusOK {
		t.Fatalf("list status=%d", status)
	}
	if items, ok := env["data"].([]any); !ok || len(items) != 1 {
		t.Fatalf("list data=%v", env["data"])
	}
	status, env = s.do(t, "GET", "/v1/bot/strategies/"+strategyID, s.token, nil)
	if status != http.StatusOK {
		t.Fatalf("detail status=%d", status)
	}
	if got := sbotData(t, env); got["source"] != source {
		t.Fatalf("detail source mismatch")
	}

	status, env = s.do(t, "POST", "/v1/bot/strategies/"+strategyID+"/compile", s.token, nil)
	if status == http.StatusServiceUnavailable && sbotErrCode(env) == "BOT-003" {
		t.Skipf("compile backend unavailable: %v", env)
	}
	if status != http.StatusOK {
		t.Fatalf("compile status=%d env=%v", status, env)
	}
	artifact := sbotData(t, env)
	fixtureWasm := sbotReadTestdata(t, "sma_cross.wasm")
	sum := sha256.Sum256(fixtureWasm)
	if artifact["sha256"] != hex.EncodeToString(sum[:]) {
		t.Fatalf("artifact sha=%v want %s", artifact["sha256"], hex.EncodeToString(sum[:]))
	}
	if artifact["compiler_version"] != "0.28.21" || artifact["schema_version"].(float64) != 1 {
		t.Fatalf("artifact meta=%v", artifact)
	}

	status, env = s.do(t, "GET", "/v1/bot/strategies/"+strategyID, s.token, nil)
	if status != http.StatusOK || sbotData(t, env)["status"] != "COMPILED" {
		t.Fatalf("detail after compile status=%d env=%v", status, env)
	}

	status, env = s.do(t, "POST", "/v1/bot/strategies/"+strategyID+"/backtest", s.token, s.backtestBody(strategyID, s.fixture.Symbol))
	if status != http.StatusCreated {
		t.Fatalf("backtest status=%d env=%v", status, env)
	}
	result := sbotData(t, env)
	runID := result["run_id"].(string)
	metrics := result["metrics"].(map[string]any)
	if result["status"] != "COMPLETED" || metrics["trade_count"].(float64) != 8 {
		t.Fatalf("backtest result=%v", result)
	}
	if len(result["equity"].([]any)) != 180 || len(result["trades"].([]any)) != 8 {
		t.Fatalf("equity/trades lengths: %d/%d", len(result["equity"].([]any)), len(result["trades"].([]any)))
	}

	status, env = s.do(t, "GET", "/v1/bot/backtests/"+runID, s.token, nil)
	if status != http.StatusOK {
		t.Fatalf("get backtest status=%d env=%v", status, env)
	}
	got := sbotData(t, env)
	if got["run_id"] != runID || got["status"] != "COMPLETED" {
		t.Fatalf("get backtest=%v", got)
	}
	if len(got["equity"].([]any)) != 180 || len(got["trades"].([]any)) != 8 {
		t.Fatalf("get backtest arrays: %d/%d", len(got["equity"].([]any)), len(got["trades"].([]any)))
	}

	// Owner isolation: owner B cannot read/update/delete/backtest/start/stop owner A's strategy.
	if status, _ := s.do(t, "GET", "/v1/bot/strategies/"+strategyID, s.tokenB, nil); status != http.StatusNotFound {
		t.Fatalf("cross-owner strategy get status=%d want 404", status)
	}
	if status, _ := s.do(t, "GET", "/v1/bot/backtests/"+runID, s.tokenB, nil); status != http.StatusNotFound {
		t.Fatalf("cross-owner backtest get status=%d want 404", status)
	}
	if status, _ := s.do(t, "PUT", "/v1/bot/strategies/"+strategyID, s.tokenB, map[string]any{"name": "hacked"}); status != http.StatusNotFound {
		t.Fatalf("cross-owner strategy update status=%d want 404", status)
	}
	if status, _ := s.do(t, "POST", "/v1/bot/strategies/"+strategyID+"/compile", s.tokenB, nil); status != http.StatusNotFound {
		t.Fatalf("cross-owner compile status=%d want 404", status)
	}
	if status, _ := s.do(t, "POST", "/v1/bot/strategies/"+strategyID+"/backtest", s.tokenB, s.backtestBody(strategyID, s.fixture.Symbol)); status != http.StatusNotFound {
		t.Fatalf("cross-owner backtest status=%d want 404", status)
	}
	if status, _ := s.do(t, "POST", "/v1/bot/strategies/"+strategyID+"/start", s.tokenB, map[string]any{
		"mode": "PAPER", "venue_id": s.venueID.String(), "instrument_id": s.instrumentID.String(),
	}); status != http.StatusNotFound {
		t.Fatalf("cross-owner start status=%d want 404", status)
	}
	if status, _ := s.do(t, "POST", "/v1/bot/strategies/"+strategyID+"/stop", s.tokenB, nil); status != http.StatusNotFound {
		t.Fatalf("cross-owner stop status=%d want 404", status)
	}
	if status, _ := s.do(t, "DELETE", "/v1/bot/strategies/"+strategyID, s.tokenB, nil); status != http.StatusNotFound {
		t.Fatalf("cross-owner delete status=%d want 404", status)
	}

	status, env = s.do(t, "PUT", "/v1/bot/strategies/"+strategyID, s.token, map[string]any{"name": "SMA E2E v2"})
	if status != http.StatusOK || sbotData(t, env)["name"] != "SMA E2E v2" {
		t.Fatalf("update status=%d env=%v", status, env)
	}
	status, env = s.do(t, "DELETE", "/v1/bot/strategies/"+strategyID, s.token, nil)
	if status != http.StatusOK {
		t.Fatalf("delete status=%d env=%v", status, env)
	}
	if status, _ := s.do(t, "GET", "/v1/bot/strategies/"+strategyID, s.token, nil); status != http.StatusNotFound {
		t.Fatalf("deleted strategy get status=%d want 404", status)
	}
}

func TestE2E_StrategyBot_NoJWT(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping e2e test")
	}
	s := setupSbotSuite(t)
	status, env := s.do(t, "GET", "/v1/bot/strategies", "", nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("no jwt status=%d want 401 env=%v", status, env)
	}
	if code := sbotErrCode(env); code != "AUTH-003" {
		t.Fatalf("no jwt error code=%q want AUTH-003", code)
	}
	status, _ = s.do(t, "POST", "/v1/bot/strategies", "", map[string]any{"name": "x", "symbol": "BTCUSDT", "source": "x"})
	if status != http.StatusUnauthorized {
		t.Fatalf("no jwt create status=%d want 401", status)
	}
	status, _ = s.do(t, "GET", "/v1/bot/strategies", "not-a-jwt", nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("invalid jwt status=%d want 401", status)
	}
}

func TestE2E_StrategyBot_BacktestNoData(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping e2e test")
	}
	s := setupSbotSuite(t)
	source := string(sbotReadTestdata(t, "sma_cross.asc"))
	status, env := s.do(t, "POST", "/v1/bot/strategies", s.token, map[string]any{
		"name": "SMA E2E NoData", "symbol": s.fixture.Symbol, "source": source,
	})
	if status != http.StatusCreated {
		t.Fatalf("create status=%d env=%v", status, env)
	}
	strategyID := sbotData(t, env)["id"].(string)

	// Backtest before compile -> BOT-001.
	status, env = s.do(t, "POST", "/v1/bot/strategies/"+strategyID+"/backtest", s.token, s.backtestBody(strategyID, s.fixture.Symbol))
	if status != http.StatusUnprocessableEntity || sbotErrCode(env) != "BOT-001" {
		t.Fatalf("uncompiled backtest status=%d env=%v", status, env)
	}
	// Validation error -> 400.
	status, env = s.do(t, "POST", "/v1/bot/strategies/"+strategyID+"/backtest", s.token, map[string]any{})
	if status != http.StatusBadRequest || sbotErrCode(env) != "COMMON-902" {
		t.Fatalf("validation backtest status=%d env=%v", status, env)
	}

	status, env = s.do(t, "POST", "/v1/bot/strategies/"+strategyID+"/compile", s.token, nil)
	if status == http.StatusServiceUnavailable && sbotErrCode(env) == "BOT-003" {
		t.Skipf("compile backend unavailable: %v", env)
	}
	if status != http.StatusOK {
		t.Fatalf("compile status=%d env=%v", status, env)
	}
	status, env = s.do(t, "POST", "/v1/bot/strategies/"+strategyID+"/backtest", s.token, s.backtestBody(strategyID, "NODATA"))
	if status != http.StatusUnprocessableEntity || sbotErrCode(env) != "BOT-004" {
		t.Fatalf("no-data backtest status=%d env=%v", status, env)
	}
	msg, _ := env["error"].(map[string]any)["message"].(string)
	if msg == "" {
		t.Fatalf("no-data error missing reason: %v", env)
	}
}

func TestE2E_StrategyBot_StartStopSession(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping e2e test")
	}
	s := setupSbotSuite(t)
	source := string(sbotReadTestdata(t, "sma_cross.asc"))
	status, env := s.do(t, "POST", "/v1/bot/strategies", s.token, map[string]any{
		"name": "SMA E2E Session", "symbol": s.fixture.Symbol, "source": source,
	})
	if status != http.StatusCreated {
		t.Fatalf("create status=%d env=%v", status, env)
	}
	strategyID := sbotData(t, env)["id"].(string)
	status, env = s.do(t, "POST", "/v1/bot/strategies/"+strategyID+"/compile", s.token, nil)
	if status == http.StatusServiceUnavailable && sbotErrCode(env) == "BOT-003" {
		t.Skipf("compile backend unavailable: %v", env)
	}
	if status != http.StatusOK {
		t.Fatalf("compile status=%d env=%v", status, env)
	}

	startBody := map[string]any{
		"mode": "PAPER", "venue_id": s.venueID.String(), "instrument_id": s.instrumentID.String(),
	}
	status, env = s.do(t, "POST", "/v1/bot/strategies/"+strategyID+"/start", s.token, startBody)
	if status != http.StatusCreated {
		t.Fatalf("start status=%d env=%v", status, env)
	}
	started := sbotData(t, env)
	sessionID := started["id"].(string)
	if started["status"] != "RUNNING" || started["checkpoint"] == nil {
		t.Fatalf("started session=%v", started)
	}

	status, env = s.do(t, "GET", "/v1/bot/sessions/"+sessionID, s.token, nil)
	if status != http.StatusOK {
		t.Fatalf("get session status=%d env=%v", status, env)
	}
	if got := sbotData(t, env); got["status"] != "RUNNING" || got["mode"] != "PAPER" {
		t.Fatalf("get session=%v", got)
	}
	if status, _ := s.do(t, "GET", "/v1/bot/sessions/"+sessionID, s.tokenB, nil); status != http.StatusNotFound {
		t.Fatalf("cross-tenant session get status=%d want 404", status)
	}

	status, env = s.do(t, "POST", "/v1/bot/strategies/"+strategyID+"/stop", s.token, nil)
	if status != http.StatusOK {
		t.Fatalf("stop status=%d env=%v", status, env)
	}
	stopped := sbotData(t, env)
	if stopped["status"] != "STOPPED" || stopped["ended_at"] == nil {
		t.Fatalf("stopped session=%v", stopped)
	}
	status, env = s.do(t, "GET", "/v1/bot/sessions/"+sessionID, s.token, nil)
	if status != http.StatusOK || sbotData(t, env)["status"] != "STOPPED" {
		t.Fatalf("get stopped session status=%d env=%v", status, env)
	}
	if status, _ := s.do(t, "POST", "/v1/bot/strategies/"+strategyID+"/stop", s.token, nil); status != http.StatusNotFound {
		t.Fatalf("second stop status=%d want 404 (no active session)", status)
	}

	// Live modes fail closed without a configured reconciler/gateway (BOT-010).
	liveBody := map[string]any{
		"mode": "LIVE_AUTO", "venue_id": s.venueID.String(), "instrument_id": s.instrumentID.String(),
		"venue_account_id": uuid.New().String(),
	}
	status, env = s.do(t, "POST", "/v1/bot/strategies/"+strategyID+"/start", s.token, liveBody)
	if status != http.StatusUnprocessableEntity || sbotErrCode(env) != "BOT-010" {
		t.Fatalf("live start without reconciler status=%d env=%v", status, env)
	}
}

func TestE2E_StrategyBot_SelfRegisteredNoTenantFlow(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping e2e test")
	}
	s := setupSbotSuite(t)
	email := fmt.Sprintf("sbot-self-%d@test.com", time.Now().UnixNano())
	password := "selfreg123456"
	status, env := s.do(t, "POST", "/v1/auth/register", "", map[string]string{
		"email": email, "password": password,
	})
	if status != http.StatusCreated {
		t.Fatalf("register status=%d env=%v", status, env)
	}
	authData := sbotData(t, env)
	token := authData["access_token"].(string)
	user := authData["user"].(map[string]any)
	userID := user["id"].(string)
	if tenant, _ := user["tenant_id"]; tenant != nil && tenant != "" {
		t.Fatalf("self-registered user should not have tenant, got %v", tenant)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = s.pool.Exec(bg, `DELETE FROM strategy_bots WHERE created_by = $1`, userID)
		_, _ = s.pool.Exec(bg, `DELETE FROM refresh_tokens WHERE user_id = $1`, userID)
		_, _ = s.pool.Exec(bg, `DELETE FROM users WHERE id = $1`, userID)
	})

	// JWT without tenant claim must not 403: list returns 200 [].
	status, env = s.do(t, "GET", "/v1/bot/strategies", token, nil)
	if status != http.StatusOK {
		t.Fatalf("self-registered list status=%d want 200 env=%v", status, env)
	}
	if arr, ok := env["data"].([]any); !ok || len(arr) != 0 {
		t.Fatalf("self-registered list should be []: %v", env)
	}

	source := string(sbotReadTestdata(t, "sma_cross.asc"))
	status, env = s.do(t, "POST", "/v1/bot/strategies", token, map[string]any{
		"name": "Self Reg Strategy", "symbol": s.fixture.Symbol, "source": source,
	})
	if status != http.StatusCreated {
		t.Fatalf("create status=%d env=%v", status, env)
	}
	strategyID := sbotData(t, env)["id"].(string)

	status, env = s.do(t, "POST", "/v1/bot/strategies/"+strategyID+"/compile", token, nil)
	if status == http.StatusServiceUnavailable && sbotErrCode(env) == "BOT-003" {
		t.Skipf("compile backend unavailable: %v", env)
	}
	if status != http.StatusOK {
		t.Fatalf("compile status=%d env=%v", status, env)
	}

	status, env = s.do(t, "POST", "/v1/bot/strategies/"+strategyID+"/backtest", token, s.backtestBody(strategyID, s.fixture.Symbol))
	if status != http.StatusCreated {
		t.Fatalf("backtest status=%d env=%v", status, env)
	}
	result := sbotData(t, env)
	runID := result["run_id"].(string)
	if result["status"] != "COMPLETED" || result["metrics"].(map[string]any)["trade_count"].(float64) != 8 {
		t.Fatalf("backtest result=%v", result)
	}
	status, env = s.do(t, "GET", "/v1/bot/backtests/"+runID, token, nil)
	if status != http.StatusOK || sbotData(t, env)["run_id"] != runID {
		t.Fatalf("get backtest status=%d env=%v", status, env)
	}

	status, env = s.do(t, "POST", "/v1/bot/strategies/"+strategyID+"/start", token, map[string]any{
		"mode": "PAPER", "venue_id": s.venueID.String(), "instrument_id": s.instrumentID.String(),
	})
	if status != http.StatusCreated {
		t.Fatalf("start status=%d env=%v", status, env)
	}
	sessionID := sbotData(t, env)["id"].(string)
	if sbotData(t, env)["status"] != "RUNNING" {
		t.Fatalf("session not running: %v", env)
	}
	status, env = s.do(t, "GET", "/v1/bot/sessions/"+sessionID, token, nil)
	if status != http.StatusOK || sbotData(t, env)["status"] != "RUNNING" {
		t.Fatalf("get session status=%d env=%v", status, env)
	}
	status, env = s.do(t, "POST", "/v1/bot/strategies/"+strategyID+"/stop", token, nil)
	if status != http.StatusOK || sbotData(t, env)["status"] != "STOPPED" {
		t.Fatalf("stop session status=%d env=%v", status, env)
	}
}
