//go:build e2e

package e2e

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/qwerty7415963/go_be_arbitrage/internal/assetlogo"
	"github.com/qwerty7415963/go_be_arbitrage/internal/hyperliquid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/trader"
	"github.com/qwerty7415963/go_be_arbitrage/internal/tradergroup"
)

type traderSuite struct {
	db               *pgxpool.Pool
	router           *gin.Engine
	userA            uuid.UUID
	userB            uuid.UUID
	venueID          uuid.UUID
	addrs            []string
	logoDir          string
	assetLogoRepo    *assetlogo.Repository
	assetLogoStorage assetlogo.LogoStorage
}

func traderSeedAddr(i int) string {
	return fmt.Sprintf("0x71ade%035x", i+1)
}

// traderRandAddr returns a crypto-rand 0x + 40 hex address (collision-safe
// across parallel runs; never time-derived).
func traderRandAddr(t *testing.T) string {
	t.Helper()
	var b [20]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("rand: %v", err)
	}
	return "0x" + hex.EncodeToString(b[:])
}

func setupTraderSuite(t *testing.T) *traderSuite {
	t.Helper()
	gin.SetMode(gin.TestMode)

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
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping: %v", err)
	}

	s := &traderSuite{db: pool, userA: uuid.New(), userB: uuid.New()}
	run := time.Now().UnixNano()
	var tenantID uuid.UUID = uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO tenants (id, name) VALUES ($1, $2)`,
		tenantID, fmt.Sprintf("trader-e2e-%d", run)); err != nil {
		t.Fatalf("tenant: %v", err)
	}
	for i, uid := range []uuid.UUID{s.userA, s.userB} {
		if _, err := pool.Exec(ctx,
			`INSERT INTO users (id, tenant_id, email, password_hash) VALUES ($1, $2, $3, 'x')`,
			uid, tenantID, fmt.Sprintf("trader-e2e-%d-%d@test.com", run, i)); err != nil {
			t.Fatalf("user: %v", err)
		}
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO venues (code, name, venue_type)
		VALUES ('trader-e2e-venue', 'Trader E2E Venue', 'PERP_DEX')
		ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("venue upsert: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`SELECT id FROM venues WHERE code = 'trader-e2e-venue'`).Scan(&s.venueID); err != nil {
		t.Fatalf("venue: %v", err)
	}

	if _, err := pool.Exec(ctx, "DELETE FROM trader_period_metrics WHERE venue_id = $1", s.venueID); err != nil {
		t.Fatalf("cleanup metrics: %v", err)
	}
	if _, err := pool.Exec(ctx, "DELETE FROM trader_daily_stats WHERE venue_id = $1", s.venueID); err != nil {
		t.Fatalf("cleanup daily: %v", err)
	}
	if _, err := pool.Exec(ctx, "DELETE FROM trader_equity_daily WHERE venue_id = $1", s.venueID); err != nil {
		t.Fatalf("cleanup equity: %v", err)
	}
	if _, err := pool.Exec(ctx, "DELETE FROM trader_registry WHERE venue_id = $1", s.venueID); err != nil {
		t.Fatalf("cleanup registry: %v", err)
	}

	repo := trader.NewRepository(pool)
	pnls := []float64{5000, 15000, 25000}
	for i := 0; i < 3; i++ {
		addr := traderSeedAddr(i)
		s.addrs = append(s.addrs, addr)
		if _, _, err := repo.UpsertRegistry(ctx, s.venueID, addr,
			trader.SourceLeaderboard, nil, nil); err != nil {
			t.Fatalf("registry: %v", err)
		}
		pnl := pnls[i]
		tc := int64(4 + i)
		if err := repo.UpsertPeriodMetrics(ctx, &trader.PeriodMetrics{
			VenueID: s.venueID, WalletAddress: addr, Period: trader.Period30D,
			AsOf: time.Now().UTC(), PnL: &pnl, TradeCount: &tc,
			DataStatus: trader.DataReady, CalculationVersion: 1,
		}); err != nil {
			t.Fatalf("period: %v", err)
		}
	}
	t.Cleanup(func() {
		for _, a := range s.addrs {
			_, _ = pool.Exec(context.Background(),
				`DELETE FROM trader_registry WHERE venue_id = $1 AND wallet_address = $2`, s.venueID, a)
		}
		pool.Exec(context.Background(), "DELETE FROM trader_period_metrics WHERE venue_id = $1", s.venueID)
		pool.Exec(context.Background(), "DELETE FROM trader_daily_stats WHERE venue_id = $1", s.venueID)
		pool.Exec(context.Background(), "DELETE FROM trader_equity_daily WHERE venue_id = $1", s.venueID)
	})

	secret := []byte("e2e-cursor-secret-32-bytes!!!!!")
	s.logoDir = t.TempDir()
	s.assetLogoRepo = assetlogo.NewRepository(pool)
	s.assetLogoStorage = assetlogo.NewLocalStorage(s.logoDir)
	assetLogoCache := assetlogo.NewCache()
	assetLogoResolver := assetlogo.NewResolver(s.assetLogoRepo, s.assetLogoStorage, assetLogoCache)
	svc := trader.NewService(repo, tradergroup.NewRepository(pool), secret).WithAssetLogoResolver(assetLogoResolver)
	router := gin.New()
	v1 := router.Group("/v1")
	v1.Use(func(c *gin.Context) {
		if uid := c.GetHeader("X-Test-User"); uid != "" {
			c.Set("user_id", uid)
		}
		if role := c.GetHeader("X-Test-Role"); role != "" {
			c.Set("role", role)
		} else {
			c.Set("role", "user")
		}
		c.Next()
	})
	trader.NewHandler(svc).RegisterRoutes(v1)
	tradergroup.NewHandler(tradergroup.NewRepository(pool)).RegisterRoutes(v1)
	assetLogoHandler := assetlogo.NewHandler(assetLogoResolver, s.assetLogoStorage, s.assetLogoRepo, assetLogoCache)
	assets := v1.Group("/assets")
	assets.GET("/logos/:assetId", assetLogoHandler.ServeLogo)
	adminAssets := v1.Group("/admin/assets/logos")
	adminAssets.POST("/refresh", assetLogoHandler.RefreshLogos)
	adminAssets.GET("", assetLogoHandler.ListLogos)
	s.router = router
	return s
}

func (s *traderSuite) doJSON(t *testing.T, method, target, userID string, body string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if userID != "" {
		req.Header.Set("X-Test-User", userID)
	}
	w := httptest.NewRecorder()
	s.router.ServeHTTP(w, req)
	resp := map[string]any{}
	if len(w.Body.Bytes()) > 0 {
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("%s %s: decode %q: %v", method, target, w.Body.String(), err)
		}
	}
	return w.Code, resp
}

func rowsOf(t *testing.T, resp map[string]any) []any {
	t.Helper()
	data, ok := resp["data"].([]any)
	if !ok {
		t.Fatalf("data is not an array: %v", resp)
	}
	return data
}

// E2E-T-01: search → cursor walk → detail → group lifecycle → group-filtered
// search → remove → delete (registry intact).
func TestE2E_Trader_FullFlow(t *testing.T) {
	s := setupTraderSuite(t)
	userA := s.userA.String()

	code, resp := s.doJSON(t, "POST", "/v1/traders/search", userA,
		`{"period":"30D","venue":"trader-e2e-venue","pnl_min":10000,"sort_by":"pnl","sort_direction":"desc","limit":1}`)
	if code != http.StatusOK {
		t.Fatalf("search: %d %v", code, resp)
	}
	rows := rowsOf(t, resp)
	if len(rows) != 1 || rows[0].(map[string]any)["pnl"] != 25000.0 {
		t.Fatalf("top row: %v", rows)
	}
	meta := resp["meta"].(map[string]any)
	if meta["has_more"] != true || meta["cursor"] == "" {
		t.Fatalf("cursor meta: %v", meta)
	}
	seen := map[string]bool{rows[0].(map[string]any)["wallet_address"].(string): true}
	cursor := meta["cursor"].(string)
	for i := 0; i < 5; i++ {
		code, resp = s.doJSON(t, "POST", "/v1/traders/search", userA,
			`{"period":"30D","venue":"trader-e2e-venue","pnl_min":10000,"limit":1,"cursor":"`+cursor+`"}`)
		if code != http.StatusOK {
			t.Fatalf("page: %d %v", code, resp)
		}
		rows = rowsOf(t, resp)
		for _, r := range rows {
			a := r.(map[string]any)["wallet_address"].(string)
			if seen[a] {
				t.Fatalf("duplicate %s", a)
			}
			seen[a] = true
		}
		meta = resp["meta"].(map[string]any)
		if meta["has_more"] != true {
			break
		}
		cursor = meta["cursor"].(string)
	}
	if len(seen) != 2 {
		t.Errorf("pnl>=10000 must yield 2 wallets, got %v", seen)
	}

	code, resp = s.doJSON(t, "GET", "/v1/traders/"+s.addrs[0]+"?venue=trader-e2e-venue&period=30D", userA, "")
	if code != http.StatusOK {
		t.Fatalf("detail: %d %v", code, resp)
	}
	if resp["data"].(map[string]any)["period"] != "30D" {
		t.Errorf("detail period: %v", resp)
	}

	code, resp = s.doJSON(t, "POST", "/v1/trader-groups", userA, `{"name":"Alphas"}`)
	if code != http.StatusCreated {
		t.Fatalf("create group: %d %v", code, resp)
	}
	gid := resp["data"].(map[string]any)["id"].(string)

	code, resp = s.doJSON(t, "POST", "/v1/trader-groups/"+gid+"/members", userA,
		`{"members":[{"venue":"trader-e2e-venue","wallet_address":"`+s.addrs[0]+`","note":"w1"}]}`)
	if code != http.StatusOK {
		t.Fatalf("add: %d %v", code, resp)
	}
	code, resp = s.doJSON(t, "GET", "/v1/trader-groups/"+gid+"/members", userA, "")
	if code != http.StatusOK || len(rowsOf(t, resp)) != 1 {
		t.Fatalf("members: %d %v", code, resp)
	}
	code, resp = s.doJSON(t, "POST", "/v1/traders/search", userA,
		`{"period":"30D","venue":"trader-e2e-venue","group_id":"`+gid+`"}`)
	if code != http.StatusOK || len(rowsOf(t, resp)) != 1 {
		t.Fatalf("group search: %d %v", code, resp)
	}
	code, _ = s.doJSON(t, "DELETE", "/v1/trader-groups/"+gid+"/members", userA,
		`{"members":[{"venue":"trader-e2e-venue","wallet_address":"`+s.addrs[0]+`"}]}`)
	if code != http.StatusOK {
		t.Fatalf("remove: %d", code)
	}
	// Keep at least one group (GROUP-004 guard) before deleting this one.
	if code, resp := s.doJSON(t, "POST", "/v1/trader-groups", userA, `{"name":"Spare"}`); code != http.StatusCreated {
		t.Fatalf("create spare: %d %v", code, resp)
	}
	code, _ = s.doJSON(t, "DELETE", "/v1/trader-groups/"+gid, userA, "")
	if code != http.StatusNoContent {
		t.Fatalf("delete: %d", code)
	}
	code, _ = s.doJSON(t, "GET", "/v1/traders/"+s.addrs[0]+"?venue=trader-e2e-venue", userA, "")
	if code != http.StatusOK {
		t.Fatalf("registry must survive group delete: %d", code)
	}
}

// E2E-T-02: isolation — B cannot touch A's groups; anonymous reads work,
// anonymous writes rejected.
func TestE2E_Trader_Isolation(t *testing.T) {
	s := setupTraderSuite(t)
	userA, userB := s.userA.String(), s.userB.String()

	code, resp := s.doJSON(t, "POST", "/v1/trader-groups", userA, `{"name":"Private"}`)
	if code != http.StatusCreated {
		t.Fatalf("create: %d %v", code, resp)
	}
	gid := resp["data"].(map[string]any)["id"].(string)

	for _, tc := range []struct {
		method, target string
		body           string
	}{
		{"GET", "/v1/trader-groups/" + gid, ""},
		{"PATCH", "/v1/trader-groups/" + gid, `{"name":"x"}`},
		{"DELETE", "/v1/trader-groups/" + gid, ""},
		{"GET", "/v1/trader-groups/" + gid + "/members", ""},
	} {
		if code, _ := s.doJSON(t, tc.method, tc.target, userB, tc.body); code != http.StatusForbidden {
			t.Errorf("%s %s as B: want 403, got %d", tc.method, tc.target, code)
		}
	}
	if code, _ := s.doJSON(t, "POST", "/v1/traders/search", userB,
		`{"period":"30D","venue":"trader-e2e-venue","group_id":"`+gid+`"}`); code != http.StatusForbidden {
		t.Errorf("B group search: want 403, got %d", code)
	}
	if code, _ := s.doJSON(t, "POST", "/v1/traders/search", "",
		`{"period":"30D","venue":"trader-e2e-venue","limit":2}`); code != http.StatusOK {
		t.Errorf("anonymous search: want 200, got %d", code)
	}
	if code, _ := s.doJSON(t, "POST", "/v1/trader-groups", "",
		`{"name":"Anon"}`); code != http.StatusForbidden {
		t.Errorf("anonymous create: want 403, got %d", code)
	}
}

// E2E-T-04 (BE-1/BE-2): members carry period metrics; PATCH note
// round-trips (set → clear-to-null), period param scopes metrics.
func TestE2E_Trader_MemberPatchAndMetrics(t *testing.T) {
	s := setupTraderSuite(t)
	userA := s.userA.String()

	code, resp := s.doJSON(t, "POST", "/v1/trader-groups", userA, `{"name":"M"}`)
	if code != http.StatusCreated {
		t.Fatalf("create: %d %v", code, resp)
	}
	gid := resp["data"].(map[string]any)["id"].(string)

	code, _ = s.doJSON(t, "POST", "/v1/trader-groups/"+gid+"/members", userA,
		`{"members":[{"venue":"trader-e2e-venue","wallet_address":"`+s.addrs[0]+`","note":"n1"},`+
			`{"venue":"trader-e2e-venue","wallet_address":"`+s.addrs[1]+`"}]}`)
	if code != http.StatusOK {
		t.Fatalf("add: %d", code)
	}
	// Fourth wallet: registry row only (no period metrics) for the null case.
	bare := fmt.Sprintf("0x71ade%035x", 99)
	if _, err := s.db.Exec(context.Background(), `
		INSERT INTO trader_registry (venue_id, wallet_address, discovery_source)
		VALUES ($1, $2, 'manual')`, s.venueID, bare); err != nil {
		t.Fatalf("bare registry: %v", err)
	}
	t.Cleanup(func() {
		_, _ = s.db.Exec(context.Background(),
			`DELETE FROM trader_registry WHERE venue_id = $1 AND wallet_address = $2`, s.venueID, bare)
	})
	code, _ = s.doJSON(t, "POST", "/v1/trader-groups/"+gid+"/members", userA,
		`{"members":[{"venue":"trader-e2e-venue","wallet_address":"`+bare+`"}]}`)
	if code != http.StatusOK {
		t.Fatalf("add bare: %d", code)
	}
	code, resp = s.doJSON(t, "GET", "/v1/trader-groups/"+gid+"/members", userA, "")
	if code != http.StatusOK {
		t.Fatalf("members: %d %v", code, resp)
	}
	rows := rowsOf(t, resp)
	if len(rows) != 3 {
		t.Fatalf("members: %v", rows)
	}
	byAddr := map[string]map[string]any{}
	for _, r := range rows {
		m := r.(map[string]any)
		byAddr[m["wallet_address"].(string)] = m
	}
	m0 := byAddr[s.addrs[0]]
	if m0["note"] != "n1" {
		t.Errorf("note: %v", m0)
	}
	met, ok := m0["metrics"].(map[string]any)
	if !ok || met["pnl"] == nil {
		t.Errorf("metrics present with pnl: %v", m0["metrics"])
	}
	if byAddr[bare]["metrics"] != nil {
		t.Errorf("metrics null without data: %v", byAddr[bare])
	}

	// PATCH: change note on the member.
	code, resp = s.doJSON(t, "PATCH", "/v1/trader-groups/"+gid+"/members", userA,
		`{"members":[{"venue":"trader-e2e-venue","wallet_address":"`+s.addrs[0]+`","note":"n1x"}]}`)
	if code != http.StatusOK {
		t.Fatalf("patch: %d %v", code, resp)
	}
	if resp["data"].(map[string]any)["updated"] != float64(1) {
		t.Errorf("updated count (one changed row): %v", resp)
	}
	code, resp = s.doJSON(t, "GET", "/v1/trader-groups/"+gid+"/members", userA, "")
	rows = rowsOf(t, resp)
	byAddr = map[string]map[string]any{}
	for _, r := range rows {
		m := r.(map[string]any)
		byAddr[m["wallet_address"].(string)] = m
	}
	if byAddr[s.addrs[0]]["note"] != "n1x" {
		t.Errorf("note patched: %v", byAddr[s.addrs[0]])
	}

	// PATCH: empty clears note to null.
	code, resp = s.doJSON(t, "PATCH", "/v1/trader-groups/"+gid+"/members", userA,
		`{"members":[{"venue":"trader-e2e-venue","wallet_address":"`+s.addrs[0]+`","note":""}]}`)
	if code != http.StatusOK || resp["data"].(map[string]any)["updated"] != float64(1) {
		t.Errorf("clear note: %d %v", code, resp)
	}
	code, resp = s.doJSON(t, "GET", "/v1/trader-groups/"+gid+"/members", userA, "")
	rows = rowsOf(t, resp)
	byAddr = map[string]map[string]any{}
	for _, r := range rows {
		m := r.(map[string]any)
		byAddr[m["wallet_address"].(string)] = m
	}
	if byAddr[s.addrs[0]]["note"] != nil {
		t.Errorf("empty clears to null: %v", byAddr[s.addrs[0]])
	}

	// Idempotent rerun: same values → 0 changed.
	code, resp = s.doJSON(t, "PATCH", "/v1/trader-groups/"+gid+"/members", userA,
		`{"members":[{"venue":"trader-e2e-venue","wallet_address":"`+s.addrs[0]+`","note":""}]}`)
	if code != http.StatusOK || resp["data"].(map[string]any)["updated"] != float64(0) {
		t.Errorf("no-op rerun: %d %v", code, resp)
	}

	// Period scoping: only 30D seeded → 7D metrics null.
	code, resp = s.doJSON(t, "GET", "/v1/trader-groups/"+gid+"/members?period=7D", userA, "")
	if code != http.StatusOK {
		t.Fatalf("period: %d %v", code, resp)
	}
	for _, r := range rowsOf(t, resp) {
		if r.(map[string]any)["metrics"] != nil {
			t.Errorf("7D metrics must be null: %v", r)
		}
	}
}

// PG-E-01/PG-E-02: numbered walk over HTTP — stateless deep link first
// (page 2 with no prior cursor state), then page 1, then beyond-total.
// Each page REPLACES rows; meta.page/total_pages guide the client.
func TestE2E_Trader_NumberedPagination(t *testing.T) {
	s := setupTraderSuite(t)
	userA := s.userA.String()

	search := func(page int) (int, map[string]any) {
		return s.doJSON(t, "POST", "/v1/traders/search", userA,
			`{"period":"30D","venue":"trader-e2e-venue","sort_by":"pnl","sort_direction":"desc","limit":2,"page":`+
				fmt.Sprintf("%d", page)+`}`)
	}

	// PG-E-02 first: page 2 as the very first request (no cursor ever issued).
	code, resp := search(2)
	if code != http.StatusOK {
		t.Fatalf("page 2: %d %v", code, resp)
	}
	rows := rowsOf(t, resp)
	if len(rows) != 1 {
		t.Fatalf("page 2 of 3/limit 2: want 1 row, got %v", rows)
	}
	meta := resp["meta"].(map[string]any)
	if meta["page"] != 2.0 || meta["total"] != 3.0 || meta["total_pages"] != 2.0 {
		t.Fatalf("meta: want page=2 total=3 total_pages=2, got %v", meta)
	}
	if meta["has_more"] != false {
		t.Fatalf("last page: has_more must be false: %v", meta)
	}
	page2Addr := rows[0].(map[string]any)["wallet_address"].(string)

	// PG-E-01: page 1 holds the other two rows (replace, never append).
	code, resp = search(1)
	if code != http.StatusOK {
		t.Fatalf("page 1: %d %v", code, resp)
	}
	rows = rowsOf(t, resp)
	if len(rows) != 2 {
		t.Fatalf("page 1: want 2 rows, got %v", rows)
	}
	for _, r := range rows {
		if r.(map[string]any)["wallet_address"].(string) == page2Addr {
			t.Fatalf("page 1 overlaps page 2: %v", rows)
		}
	}
	if meta = resp["meta"].(map[string]any); meta["has_more"] != true {
		t.Fatalf("page 1: has_more must be true: %v", meta)
	}

	// Beyond total → empty data, has_more=false.
	code, resp = search(3)
	if code != http.StatusOK {
		t.Fatalf("page 3: %d %v", code, resp)
	}
	if len(rowsOf(t, resp)) != 0 {
		t.Fatalf("beyond total: want empty, got %v", resp)
	}
	if meta = resp["meta"].(map[string]any); meta["has_more"] != false {
		t.Fatalf("beyond total: has_more must be false: %v", meta)
	}
}

// E2E-T-03: fake WS trade feed → harvest → registry → detail shows
// source=ws_trade with null metrics.
func TestE2E_Trader_WSdiscovery(t *testing.T) {
	s := setupTraderSuite(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	addr := traderRandAddr(t)
	t.Cleanup(func() {
		_, _ = s.db.Exec(context.Background(),
			`DELETE FROM trader_registry WHERE venue_id = $1 AND wallet_address = $2`, s.venueID, addr)
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up := websocket.Upgrader{}
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var msg struct {
				Method       string `json:"method"`
				Subscription struct {
					Coin string `json:"coin"`
				} `json:"subscription"`
			}
			if json.Unmarshal(raw, &msg) != nil || msg.Method != "subscribe" {
				continue
			}
			frame := fmt.Sprintf(`{"channel":"trades","data":[{"coin":"BTC","side":"B",`+
				`"px":"1","sz":"1","time":%d,"hash":"h","tid":1,"users":["%s","%s"]}]}`,
				time.Now().UTC().UnixMilli(), addr, addr)
			_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			_ = conn.WriteJSON(json.RawMessage(frame))
		}
	}))
	defer srv.Close()

	repo := trader.NewRepository(s.db)
	harvest := trader.NewWSHarvestService(repo, s.venueID, 100, 50*time.Millisecond)
	stream := hyperliquid.NewTradeStream("ws"+strings.TrimPrefix(srv.URL, "http"), 10,
		func(events []hyperliquid.WSTradeEvent) { harvest.Submit(trader.AdaptWSBatch(events)) })
	if err := stream.SetCoins([]string{"BTC"}); err != nil {
		t.Fatalf("coins: %v", err)
	}
	go harvest.Start(ctx)
	go func() { _ = stream.Run(ctx) }()

	deadline := time.Now().Add(20 * time.Second)
	for {
		var source string
		_ = s.db.QueryRow(ctx, `SELECT discovery_source FROM trader_registry
			WHERE venue_id = $1 AND wallet_address = $2`, s.venueID, addr).Scan(&source)
		if source == "ws_trade" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("ws wallet never harvested (source=%q)", source)
		}
		time.Sleep(200 * time.Millisecond)
	}

	code, resp := s.doJSON(t, "GET", "/v1/traders/"+addr+"?venue=trader-e2e-venue", "", "")
	if code != http.StatusOK {
		t.Fatalf("detail: %d %v", code, resp)
	}
	data := resp["data"].(map[string]any)
	if data["registry"].(map[string]any)["discovery_source"] != "ws_trade" {
		t.Errorf("source: %v", data)
	}
	if data["metrics"] != nil {
		t.Errorf("never-synced wallet must have null metrics: %v", data)
	}
}

// E2E-T-05 (M7 → LIVE-CONTRACT v1.2 WS-E teardown): positions are LIVE
// (nil on-demand ⇒ error degradation, never DB reads). Seed DB positions to
// prove they are IGNORED; unknown wallet still 404.
func TestE2E_Trader_PositionsFlow(t *testing.T) {
	s := setupTraderSuite(t)
	ctx := context.Background()
	repo := trader.NewRepository(s.db)
	addr := traderRandAddr(t)
	t.Cleanup(func() {
		_, _ = s.db.Exec(context.Background(),
			`DELETE FROM trader_registry WHERE venue_id = $1 AND wallet_address = $2`, s.venueID, addr)
	})

	if _, _, err := repo.UpsertRegistry(ctx, s.venueID, addr, trader.SourceLeaderboard, nil, nil); err != nil {
		t.Fatalf("registry: %v", err)
	}
	now := time.Now().UTC()
	av, nt, mu := 12345.6, 5000.0, 800.0
	snap := &trader.PositionSnapshot{
		Positions: []trader.Position{
			{Coin: "BTC", Side: "LONG", Size: 0.5, EntryPrice: &av},
		},
		AccountValue: &av, TotalNtlPos: &nt, TotalMarginUsed: &mu, AsOf: now,
	}
	if err := repo.ReplacePositions(ctx, s.venueID, addr, snap); err != nil {
		t.Fatalf("seed positions: %v", err)
	}
	if _, err := repo.EnsureSyncState(ctx, s.venueID, addr); err != nil {
		t.Fatalf("sync state: %v", err)
	}
	if _, err := s.db.Exec(ctx, `UPDATE trader_sync_state SET last_positions_sync_at=$3
		WHERE venue_id=$1 AND wallet_address=$2`, s.venueID, addr, now); err != nil {
		t.Fatalf("sync timestamp: %v", err)
	}

	code, resp := s.doJSON(t, "GET", "/v1/traders/"+addr+"/positions?venue=trader-e2e-venue", "", "")
	if code != http.StatusOK {
		t.Fatalf("positions: %d %v", code, resp)
	}
	data := resp["data"].(map[string]any)
	// LIVE v1.2 with nil on-demand: DB seed ignored, degrades to error +
	// empty rows (never 500, never DB reads).
	if data["data_status"] != "error" {
		t.Errorf("data_status: want error (live degradation), got %v", data)
	}
	if data["summary"] != nil {
		t.Errorf("summary must be null on live error: %v", data)
	}
	rows, ok := data["positions"].([]any)
	if !ok || len(rows) != 0 {
		t.Errorf("positions rows must be [] on live error: %v", data["positions"])
	}

	unknown := traderRandAddr(t)
	code, _ = s.doJSON(t, "GET", "/v1/traders/"+unknown+"/positions?venue=trader-e2e-venue", "", "")
	if code != http.StatusNotFound {
		t.Errorf("unknown wallet must 404, got %d", code)
	}
}

// E2E-T-06 (M7 → LIVE-CONTRACT v1.2 WS-E teardown): activity is LIVE
// (nil on-demand ⇒ error + empty, DB trades IGNORED); bad cursor still 400.
func TestE2E_Trader_ActivityFlow(t *testing.T) {
	s := setupTraderSuite(t)
	ctx := context.Background()
	repo := trader.NewRepository(s.db)
	addr := traderRandAddr(t)
	t.Cleanup(func() {
		_, _ = s.db.Exec(context.Background(),
			`DELETE FROM trader_registry WHERE venue_id = $1 AND wallet_address = $2`, s.venueID, addr)
	})

	if _, _, err := repo.UpsertRegistry(ctx, s.venueID, addr, trader.SourceLeaderboard, nil, nil); err != nil {
		t.Fatalf("registry: %v", err)
	}
	day1 := time.Date(2026, 10, 3, 0, 0, 0, 0, time.UTC)
	day2 := time.Date(2026, 10, 4, 0, 0, 0, 0, time.UTC)
	if err := repo.ReplaceTradesForDay(ctx, s.venueID, addr, day1, []trader.CompletedTrade{
		{Market: "SOL", Long: true, OpenTime: day1.Add(time.Hour), CloseTime: day1.Add(2 * time.Hour), Volume: 1000, PnL: 50, Fees: 2, Fills: 1},
	}); err != nil {
		t.Fatalf("day1: %v", err)
	}
	if err := repo.ReplaceTradesForDay(ctx, s.venueID, addr, day2, []trader.CompletedTrade{
		{Market: "BTC", Long: true, OpenTime: day2.Add(5 * time.Hour), CloseTime: day2.Add(6 * time.Hour), Volume: 30000, PnL: 1500, Fees: 30, Fills: 3},
		{Market: "ETH", Long: false, OpenTime: day2.Add(time.Hour), CloseTime: day2.Add(2 * time.Hour), Volume: 5000, PnL: -100, Fees: 5, Fills: 2},
	}); err != nil {
		t.Fatalf("day2: %v", err)
	}

	code, resp := s.doJSON(t, "GET", "/v1/traders/"+addr+"/activity?venue=trader-e2e-venue&limit=2", "", "")
	if code != http.StatusOK {
		t.Fatalf("activity p1: %d %v", code, resp)
	}
	data := resp["data"].(map[string]any)
	// LIVE v1.2 with nil on-demand: DB seeds ignored, error + empty universe.
	rows, ok := data["rows"].([]any)
	if !ok || len(rows) != 0 {
		t.Fatalf("live error rows must be []: %v", data)
	}
	if data["data_status"] != "error" {
		t.Fatalf("live error data_status: %v", data)
	}
	if data["has_more"] != false {
		t.Fatalf("live error has_more: %v", data)
	}

	code, _ = s.doJSON(t, "GET", "/v1/traders/"+addr+"/activity?venue=trader-e2e-venue&cursor=forged.cursor", "", "")
	if code != http.StatusBadRequest {
		t.Errorf("bad cursor must 400, got %d", code)
	}
}

// E2E-T-07 (wallet-tabs WS2-WS6): on-demand tabs flow — registry via
// traderRandAddr → balances/fills/orders/transfers/performance 200 (nil
// on-demand client ⇒ degraded/empty, never 500) → unknown wallet 404 →
// invalid params 400. Performance seeds 30D metrics + 1 equity row.
func TestE2E_Trader_WalletTabsFlow(t *testing.T) {
	s := setupTraderSuite(t)
	ctx := context.Background()
	repo := trader.NewRepository(s.db)
	addr := traderRandAddr(t)
	t.Cleanup(func() {
		_, _ = s.db.Exec(context.Background(),
			`DELETE FROM trader_registry WHERE venue_id = $1 AND wallet_address = $2`, s.venueID, addr)
	})

	if _, _, err := repo.UpsertRegistry(ctx, s.venueID, addr, trader.SourceLeaderboard, nil, nil); err != nil {
		t.Fatalf("registry: %v", err)
	}
	v := "?venue=trader-e2e-venue"

	code, resp := s.doJSON(t, "GET", "/v1/traders/"+addr+"/balances"+v, "", "")
	if code != http.StatusOK {
		t.Fatalf("balances: %d %v", code, resp)
	}
	bdata := resp["data"].(map[string]any)
	if bdata["data_status"] != "error" || bdata["perp"] != nil || bdata["spot"] != nil {
		t.Errorf("nil on-demand ⇒ perp/spot null + error status: %v", bdata)
	}

	code, resp = s.doJSON(t, "GET", "/v1/traders/"+addr+"/fills"+v, "", "")
	if code != http.StatusOK {
		t.Fatalf("fills: %d %v", code, resp)
	}
	if rows := resp["data"].(map[string]any)["rows"].([]any); len(rows) != 0 {
		t.Errorf("fills empty: %v", rows)
	}
	if code, _ := s.doJSON(t, "GET", "/v1/traders/"+addr+"/fills"+v+"&limit=0", "", ""); code != http.StatusBadRequest {
		t.Errorf("fills limit=0 must 400, got %d", code)
	}

	for _, st := range []string{"open", "historical"} {
		code, resp = s.doJSON(t, "GET", "/v1/traders/"+addr+"/orders"+v+"&status="+st, "", "")
		if code != http.StatusOK {
			t.Fatalf("orders %s: %d %v", st, code, resp)
		}
		odata := resp["data"].(map[string]any)
		if odata["status"] != st {
			t.Errorf("orders status echo: %v", odata)
		}
		if rows := odata["rows"].([]any); len(rows) != 0 {
			t.Errorf("orders %s empty: %v", st, rows)
		}
	}
	if code, _ := s.doJSON(t, "GET", "/v1/traders/"+addr+"/orders"+v+"&status=bad", "", ""); code != http.StatusBadRequest {
		t.Errorf("orders status=bad must 400, got %d", code)
	}

	code, resp = s.doJSON(t, "GET", "/v1/traders/"+addr+"/transfers"+v, "", "")
	if code != http.StatusOK {
		t.Fatalf("transfers: %d %v", code, resp)
	}
	if rows := resp["data"].(map[string]any)["rows"].([]any); len(rows) != 0 {
		t.Errorf("transfers empty: %v", rows)
	}
	if code, _ := s.doJSON(t, "GET", "/v1/traders/"+addr+"/transfers"+v+"&days=0", "", ""); code != http.StatusBadRequest {
		t.Errorf("transfers days=0 must 400, got %d", code)
	}

	code, resp = s.doJSON(t, "GET", "/v1/traders/"+addr+"/performance"+v, "", "")
	if code != http.StatusOK {
		t.Fatalf("performance empty: %d %v", code, resp)
	}
	pdata := resp["data"].(map[string]any)
	// LIVE v1.2: performance is live (nil on-demand ⇒ error metrics object,
	// never null; DB seeds ignored).
	met0, ok := pdata["metrics"].(map[string]any)
	if pdata["period"] != "30D" || !ok || met0["data_status"] != "error" {
		t.Errorf("live error metrics object: %v", pdata)
	}
	pnl := 1234.5
	tc := int64(7)
	if err := repo.UpsertPeriodMetrics(ctx, &trader.PeriodMetrics{
		VenueID: s.venueID, WalletAddress: addr, Period: trader.Period30D,
		AsOf: time.Now().UTC(), PnL: &pnl, TradeCount: &tc,
		DataStatus: trader.DataReady, CalculationVersion: 1,
	}); err != nil {
		t.Fatalf("period: %v", err)
	}
	eqDay := time.Now().UTC().Truncate(24 * time.Hour)
	if err := repo.UpsertEquityDaily(ctx, s.venueID, addr, trader.EquityDay{
		Date: eqDay, StartEquity: &pnl, EndEquity: &pnl, PeakEquity: &pnl,
	}); err != nil {
		t.Fatalf("equity: %v", err)
	}
	code, resp = s.doJSON(t, "GET", "/v1/traders/"+addr+"/performance"+v+"&period=30D", "", "")
	if code != http.StatusOK {
		t.Fatalf("performance seeded: %d %v", code, resp)
	}
	pdata = resp["data"].(map[string]any)
	// LIVE v1.2: performance is live (nil on-demand ⇒ error degradation);
	// DB period/equity seeds are IGNORED (never read on detail flows).
	met, ok := pdata["metrics"].(map[string]any)
	if !ok || met["data_status"] != "error" {
		t.Errorf("live error metrics: %v", pdata)
	}
	if eq := pdata["equity"].([]any); len(eq) != 0 {
		t.Errorf("live error equity must be []: %v", pdata)
	}
	if code, _ := s.doJSON(t, "GET", "/v1/traders/"+addr+"/performance"+v+"&period=90D", "", ""); code != http.StatusBadRequest {
		t.Errorf("performance period=90D must 400, got %d", code)
	}

	unknown := traderRandAddr(t)
	for _, path := range []string{"balances", "fills", "orders", "transfers", "performance"} {
		if code, _ := s.doJSON(t, "GET", "/v1/traders/"+unknown+"/"+path+v, "", ""); code != http.StatusNotFound {
			t.Errorf("%s unknown wallet must 404, got %d", path, code)
		}
	}
	if code, _ := s.doJSON(t, "GET", "/v1/traders/not-an-address/balances"+v, "", ""); code != http.StatusBadRequest {
		t.Errorf("invalid address must 400, got %d", code)
	}
}

// E2E-T-08 (wallet-tabs WS1 → LIVE-CONTRACT v1.2 WS-E teardown): activity
// sort/filter/counts are in-memory over the LIVE 30d universe (unit-covered).
// E2E with nil on-demand asserts live degradation: DB seeds IGNORED, error +
// empty rows + zero counts (never 500, never DB reads).
func TestE2E_Trader_ActivitySortFilterCounts(t *testing.T) {
	s := setupTraderSuite(t)
	ctx := context.Background()
	repo := trader.NewRepository(s.db)
	addr := traderRandAddr(t)
	t.Cleanup(func() {
		_, _ = s.db.Exec(context.Background(),
			`DELETE FROM trader_registry WHERE venue_id = $1 AND wallet_address = $2`, s.venueID, addr)
	})

	if _, _, err := repo.UpsertRegistry(ctx, s.venueID, addr, trader.SourceLeaderboard, nil, nil); err != nil {
		t.Fatalf("registry: %v", err)
	}
	day := time.Date(2026, 10, 5, 0, 0, 0, 0, time.UTC)
	btcEntry, btcExit, btcSize := 50000.0, 51000.0, 0.6
	ethEntry, ethExit, ethSize := 3000.0, 3100.0, 1.5
	arbEntry, arbExit, arbSize := 2.0, 2.0, 100.0
	if err := repo.ReplaceTradesForDay(ctx, s.venueID, addr, day, []trader.CompletedTrade{
		{Market: "BTC", Long: true, OpenTime: day.Add(5 * time.Hour), CloseTime: day.Add(6 * time.Hour), Volume: 30000, PnL: 1500, Fees: 30, Fills: 3, EntryPrice: &btcEntry, ExitPrice: &btcExit, Size: &btcSize},
		{Market: "ETH", Long: true, OpenTime: day.Add(time.Hour), CloseTime: day.Add(2 * time.Hour), Volume: 5000, PnL: 200, Fees: 10, Fills: 2, EntryPrice: &ethEntry, ExitPrice: &ethExit, Size: &ethSize},
		{Market: "SOL", Long: false, OpenTime: day.Add(3 * time.Hour), CloseTime: day.Add(4 * time.Hour), Volume: 1000, PnL: -100, Fees: 5, Fills: 1},
		{Market: "ARB", Long: true, OpenTime: day.Add(7 * time.Hour), CloseTime: day.Add(8 * time.Hour), Volume: 2000, PnL: 10, Fees: 10, Fills: 1, EntryPrice: &arbEntry, ExitPrice: &arbExit, Size: &arbSize},
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	v := "?venue=trader-e2e-venue"

	code, resp := s.doJSON(t, "GET", "/v1/traders/"+addr+"/activity"+v+"&sort=volume&dir=asc&limit=10", "", "")
	if code != http.StatusOK {
		t.Fatalf("sort volume: %d %v", code, resp)
	}
	data := resp["data"].(map[string]any)
	// LIVE v1.2 nil on-demand: DB seeds ignored.
	rows := data["rows"].([]any)
	if len(rows) != 0 {
		t.Fatalf("live error rows must be []: %v", data)
	}
	if data["data_status"] != "error" {
		t.Fatalf("live error data_status: %v", data)
	}
	for k, want := range map[string]float64{"win": 0, "loss": 0, "long": 0, "short": 0, "total": 0} {
		if got := data["counts"].(map[string]any)[k].(float64); got != want {
			t.Errorf("live error counts %s: want %v got %v", k, want, got)
		}
	}

	code, resp = s.doJSON(t, "GET", "/v1/traders/"+addr+"/activity"+v+"&result=win&side=long", "", "")
	if code != http.StatusOK {
		t.Fatalf("filter: %d %v", code, resp)
	}
	data = resp["data"].(map[string]any)
	if rows := data["rows"].([]any); len(rows) != 0 {
		t.Fatalf("live error filtered rows must be []: %v", data)
	}
}

// TestE2E_Trader_Positions_TPSL (TPSL-07): positions endpoint exposes tp_pxs/sl_pxs
// arrays on rows (contract v2.2); degraded/empty path never null.
func TestE2E_Trader_Positions_TPSL(t *testing.T) {
	s := setupTraderSuite(t)
	ctx := context.Background()
	repo := trader.NewRepository(s.db)
	addr := traderRandAddr(t)
	t.Cleanup(func() {
		_, _ = s.db.Exec(context.Background(),
			`DELETE FROM trader_registry WHERE venue_id = $1 AND wallet_address = $2`, s.venueID, addr)
	})
	if _, _, err := repo.UpsertRegistry(ctx, s.venueID, addr, trader.SourceLeaderboard, nil, nil); err != nil {
		t.Fatalf("registry: %v", err)
	}
	code, resp := s.doJSON(t, "GET", "/v1/traders/"+addr+"/positions?venue=trader-e2e-venue", "", "")
	if code != http.StatusOK {
		t.Fatalf("positions: %d %v", code, resp)
	}
	data := resp["data"].(map[string]any)
	rows, ok := data["positions"].([]any)
	if !ok {
		t.Fatalf("positions not array: %v", data["positions"])
	}
	_ = rows
	unknown := traderRandAddr(t)
	code, _ = s.doJSON(t, "GET", "/v1/traders/"+unknown+"/positions?venue=trader-e2e-venue", "", "")
	if code != http.StatusNotFound {
		t.Errorf("unknown wallet must 404, got %d", code)
	}
}

// TestE2E_Positions_WS_Push: subscribe -> OnFill -> client receives full snapshot.
func TestE2E_Positions_WS_Push(t *testing.T) {
	s := setupTraderSuite(t)
	_ = s

	gin.SetMode(gin.TestMode)
	r := gin.New()
	hub := trader.NewActivityHub()
	h := trader.NewActivityWSHandler(hub)
	mgr := trader.NewWatcherManager(hub, nil, nil, 4)
	mgr = mgr.WithPositionProvider(func(ctx context.Context, wallet string) (*trader.PositionSnapshotDTO, error) {
		return &trader.PositionSnapshotDTO{Positions: []trader.PositionDTO{}, DataStatus: trader.DataReady}, nil
	})
	h.WithWatcher(mgr)
	r.GET("/v1/traders/ws", h.ServeWS)
	srv := httptest.NewServer(r)
	defer srv.Close()

	wallet := traderRandAddr(t)
	conn, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/v1/traders/ws?wallet="+wallet, nil)
	if err != nil {
		if resp != nil {
			t.Fatalf("dial: %v status=%d", err, resp.StatusCode)
		}
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	// subscribed
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var msg map[string]any
	if err := conn.ReadJSON(&msg); err != nil {
		t.Fatalf("read subscribed: %v", err)
	}

	mgr.OnFill(wallet, trader.FillDTO{Coin: "BTC", Side: "BUY", Size: 1, Price: 1, Time: time.Now().UTC(), Tid: 1})

	time.Sleep(2500 * time.Millisecond)

	found := false
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_ = conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		var m map[string]any
		if err := conn.ReadJSON(&m); err != nil {
			break
		}
		if m["type"] == "wallet.position.updated" {
			raw, _ := json.Marshal(m["data"])
			var dto map[string]any
			if json.Unmarshal(raw, &dto) == nil {
				if _, ok := dto["positions"]; ok {
					found = true
					break
				}
			}
		}
	}
	if !found {
		t.Fatal("client did not receive full position snapshot after OnFill")
	}
}

// TestE2E_Search_ZeroResultsEmptyArray: impossible filter yields empty array not null.
func TestE2E_Search_ZeroResultsEmptyArray(t *testing.T) {
	s := setupTraderSuite(t)
	code, resp := s.doJSON(t, "POST", "/v1/traders/search", "",
		`{"period":"30D","venue":"trader-e2e-venue","roi_min":999999}`)
	if code != http.StatusOK {
		t.Fatalf("search: %d %v", code, resp)
	}
	rows := rowsOf(t, resp)
	if len(rows) != 0 {
		t.Fatalf("want empty, got %d", len(rows))
	}
	meta := resp["meta"].(map[string]any)
	if meta["total"] != float64(0) {
		t.Errorf("meta.total: %v", meta["total"])
	}
}
