package search

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/httpserver/middleware"
)

type suggestEnvelope struct {
	Success bool            `json:"success"`
	Data    SuggestResponse `json:"data"`
	Error   *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func newSearchRouter(service *Service) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/v1/search/suggest", NewHandler(service).Suggest)
	return r
}

func performSearch(r http.Handler, target string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("Accept-Language", "en")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func decodeEnvelope(t *testing.T, w *httptest.ResponseRecorder) suggestEnvelope {
	t.Helper()
	var body suggestEnvelope
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %q: %v", w.Body.String(), err)
	}
	return body
}

func threeWallets() func(context.Context, NormalizedQuery, int) ([]WalletResult, error) {
	return func(context.Context, NormalizedQuery, int) ([]WalletResult, error) {
		return []WalletResult{
			{Address: "0xa1", Venue: "binance", VenueName: "Binance", Score: 900},
			{Address: "0xa2", Venue: "binance", VenueName: "Binance", Score: 900},
			{Address: "0xa3", Venue: "binance", VenueName: "Binance", Score: 900},
		}, nil
	}
}

func threeMarkets() func(context.Context, NormalizedQuery, int) ([]MarketResult, error) {
	return func(context.Context, NormalizedQuery, int) ([]MarketResult, error) {
		id := uuid.New()
		return []MarketResult{
			{VenueID: id, Venue: "binance", VenueName: "Binance", Market: "AAA", Score: 1000},
			{VenueID: uuid.New(), Venue: "binance", VenueName: "Binance", Market: "BBB", Score: 1000},
			{VenueID: uuid.New(), Venue: "binance", VenueName: "Binance", Market: "CCC", Score: 1000},
		}, nil
	}
}

func TestHandler_Suggest_DefaultLimit(t *testing.T) {
	repo := &fakeRepo{walletT1: threeWallets(), marketT1: threeMarkets()}
	w := performSearch(newSearchRouter(NewService(repo)), "/v1/search/suggest?q=btc")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	body := decodeEnvelope(t, w)
	if !body.Success {
		t.Fatal("success = false")
	}
	if body.Data.Query != "btc" {
		t.Fatalf("query = %q", body.Data.Query)
	}
	if len(body.Data.Wallets) != 3 || len(body.Data.Markets) != 3 {
		t.Fatalf("wallets/markets = %d/%d", len(body.Data.Wallets), len(body.Data.Markets))
	}
	if repo.walletT1Limit != 15 || repo.marketT1Limit != 15 {
		t.Fatalf("repo limits = %d/%d, want 15/15", repo.walletT1Limit, repo.marketT1Limit)
	}
}

func TestHandler_Suggest_ClampedLimit(t *testing.T) {
	repo := &fakeRepo{walletT1: threeWallets(), marketT1: threeMarkets()}
	w := performSearch(newSearchRouter(NewService(repo)), "/v1/search/suggest?q=btc&limit=99")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	if repo.walletT1Limit != 30 || repo.marketT1Limit != 30 {
		t.Fatalf("repo limits = %d/%d, want 30/30", repo.walletT1Limit, repo.marketT1Limit)
	}
}

func TestHandler_Suggest_InvalidLimitFallsBack(t *testing.T) {
	repo := &fakeRepo{walletT1: threeWallets(), marketT1: threeMarkets()}
	w := performSearch(newSearchRouter(NewService(repo)), "/v1/search/suggest?q=btc&limit=abc")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	if repo.walletT1Limit != 15 {
		t.Fatalf("wallet candidate limit = %d, want default 15", repo.walletT1Limit)
	}
}

func TestHandler_Suggest_ZeroLimitClampsToOne(t *testing.T) {
	repo := &fakeRepo{walletT1: threeWallets(), marketT1: threeMarkets()}
	w := performSearch(newSearchRouter(NewService(repo)), "/v1/search/suggest?q=btc&limit=0")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	body := decodeEnvelope(t, w)
	if len(body.Data.Wallets) != 1 || len(body.Data.Markets) != 1 {
		t.Fatalf("wallets/markets = %d/%d, want 1/1", len(body.Data.Wallets), len(body.Data.Markets))
	}
	if repo.walletT1Limit != 10 {
		t.Fatalf("wallet candidate limit = %d, want 10", repo.walletT1Limit)
	}
}

func TestHandler_Suggest_ShortQueryReturnsEmpty(t *testing.T) {
	repo := &fakeRepo{}
	w := performSearch(newSearchRouter(NewService(repo)), "/v1/search/suggest?q=b")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	body := decodeEnvelope(t, w)
	if body.Data.Wallets == nil || body.Data.Markets == nil {
		t.Fatal("arrays must not be nil")
	}
	if len(body.Data.Wallets) != 0 || len(body.Data.Markets) != 0 {
		t.Fatalf("wallets/markets = %d/%d", len(body.Data.Wallets), len(body.Data.Markets))
	}
	if repo.walletT1Limit != 0 {
		t.Fatal("repo should not be called for a short query")
	}
	raw := w.Body.String()
	if !strings.Contains(raw, `"wallets":[]`) || !strings.Contains(raw, `"markets":[]`) {
		t.Fatalf("empty arrays not serialized: %s", raw)
	}
}

func TestHandler_Suggest_OversizedQueryReturns400(t *testing.T) {
	repo := &fakeRepo{}
	q := strings.Repeat("a", MaxQueryLen+1)
	w := performSearch(newSearchRouter(NewService(repo)), "/v1/search/suggest?q="+q)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
	body := decodeEnvelope(t, w)
	if body.Success {
		t.Fatal("success = true")
	}
	if body.Error == nil || body.Error.Code != "COMMON-902" {
		t.Fatalf("error = %+v, want COMMON-902", body.Error)
	}
}

func TestHandler_Suggest_ServiceErrorReturns500(t *testing.T) {
	repo := &fakeRepo{
		walletT1: func(context.Context, NormalizedQuery, int) ([]WalletResult, error) {
			return nil, errors.New("db down")
		},
	}
	w := performSearch(newSearchRouter(NewService(repo)), "/v1/search/suggest?q=btc")
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", w.Code)
	}
	body := decodeEnvelope(t, w)
	if body.Error == nil || body.Error.Code != "COMMON-999" {
		t.Fatalf("error = %+v, want COMMON-999", body.Error)
	}
}

func TestHandler_Suggest_RateLimited(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/v1/search/suggest", middleware.SearchRateLimit(), NewHandler(NewService(&fakeRepo{})).Suggest)

	for i := 0; i < 300; i++ {
		w := performSearch(r, "/v1/search/suggest?q=b")
		if w.Code != http.StatusOK {
			t.Fatalf("request %d status = %d, want 200", i+1, w.Code)
		}
	}

	w := performSearch(r, "/v1/search/suggest?q=b")
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", w.Code)
	}
	if w.Header().Get("Retry-After") == "" {
		t.Fatal("missing Retry-After header")
	}
	body := decodeEnvelope(t, w)
	if body.Error == nil || body.Error.Code != "RATE_LIMITED" {
		t.Fatalf("error = %+v, want RATE_LIMITED", body.Error)
	}
}
