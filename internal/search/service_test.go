package search

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
)

type fakeRepo struct {
	walletT1 func(ctx context.Context, q NormalizedQuery, limit int) ([]WalletResult, error)
	walletT2 func(ctx context.Context, q NormalizedQuery, limit int, exclude []string) ([]WalletResult, error)
	marketT1 func(ctx context.Context, q NormalizedQuery, limit int) ([]MarketResult, error)
	marketT2 func(ctx context.Context, q NormalizedQuery, limit int, exclude []MarketKey) ([]MarketResult, error)

	walletT1Limit   int
	marketT1Limit   int
	walletT2Calls   int
	marketT2Calls   int
	walletT2Limit   int
	marketT2Limit   int
	walletT2Exclude []string
	marketT2Exclude []MarketKey
}

func (f *fakeRepo) WalletCandidatesTier1(ctx context.Context, q NormalizedQuery, limit int) ([]WalletResult, error) {
	f.walletT1Limit = limit
	if f.walletT1 != nil {
		return f.walletT1(ctx, q, limit)
	}
	return []WalletResult{}, nil
}

func (f *fakeRepo) WalletCandidatesFuzzy(ctx context.Context, q NormalizedQuery, limit int, exclude []string) ([]WalletResult, error) {
	f.walletT2Calls++
	f.walletT2Limit = limit
	f.walletT2Exclude = exclude
	if f.walletT2 != nil {
		return f.walletT2(ctx, q, limit, exclude)
	}
	return []WalletResult{}, nil
}

func (f *fakeRepo) MarketCandidatesTier1(ctx context.Context, q NormalizedQuery, limit int) ([]MarketResult, error) {
	f.marketT1Limit = limit
	if f.marketT1 != nil {
		return f.marketT1(ctx, q, limit)
	}
	return []MarketResult{}, nil
}

func (f *fakeRepo) MarketCandidatesFuzzy(ctx context.Context, q NormalizedQuery, limit int, exclude []MarketKey) ([]MarketResult, error) {
	f.marketT2Calls++
	f.marketT2Limit = limit
	f.marketT2Exclude = exclude
	if f.marketT2 != nil {
		return f.marketT2(ctx, q, limit, exclude)
	}
	return []MarketResult{}, nil
}

func strPtr(s string) *string { return &s }

func TestService_Suggest_ShortQueryReturnsEmptyArrays(t *testing.T) {
	repo := &fakeRepo{
		walletT1: func(context.Context, NormalizedQuery, int) ([]WalletResult, error) {
			t.Fatal("wallet repo should not be called")
			return nil, nil
		},
	}
	resp, err := NewService(repo).Suggest(context.Background(), "  a ", 5)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.Query != "a" {
		t.Fatalf("Query = %q, want %q", resp.Query, "a")
	}
	if resp.Wallets == nil || resp.Markets == nil {
		t.Fatal("arrays must not be nil")
	}
	if len(resp.Wallets) != 0 || len(resp.Markets) != 0 {
		t.Fatalf("expected empty arrays, got %d/%d", len(resp.Wallets), len(resp.Markets))
	}
	raw, _ := json.Marshal(resp)
	if !strings.Contains(string(raw), `"wallets":[]`) || !strings.Contains(string(raw), `"markets":[]`) {
		t.Fatalf("arrays serialized as null: %s", raw)
	}
}

func TestService_Suggest_LongQueryReturnsValidationError(t *testing.T) {
	_, err := NewService(&fakeRepo{}).Suggest(context.Background(), strings.Repeat("a", MaxQueryLen+1), 5)
	if err == nil {
		t.Fatal("expected error")
	}
	appErr := domain.GetAppError(err)
	if appErr.Code != domain.ErrCodeValidation {
		t.Fatalf("code = %s, want %s", appErr.Code, domain.ErrCodeValidation)
	}
	if appErr.StatusCode != 400 {
		t.Fatalf("status = %d, want 400", appErr.StatusCode)
	}
}

func TestService_Suggest_FullAddressExactOnly(t *testing.T) {
	addr := "0x" + strings.Repeat("b", 40)
	repo := &fakeRepo{
		walletT1: func(context.Context, NormalizedQuery, int) ([]WalletResult, error) {
			return []WalletResult{
				{Address: addr, Venue: "binance", VenueName: "Binance", Score: 1000},
				{Address: addr, Venue: "hyperliquid", VenueName: "Hyperliquid", Score: 1000},
				{Address: "0x" + strings.Repeat("c", 40), Venue: "binance", VenueName: "Binance", Score: 800},
			}, nil
		},
		walletT2: func(context.Context, NormalizedQuery, int, []string) ([]WalletResult, error) {
			t.Fatal("fuzzy should not run for a full address")
			return nil, nil
		},
		marketT1: func(context.Context, NormalizedQuery, int) ([]MarketResult, error) {
			t.Fatal("market search should not run for a full address")
			return nil, nil
		},
		marketT2: func(context.Context, NormalizedQuery, int, []MarketKey) ([]MarketResult, error) {
			t.Fatal("market fuzzy should not run for a full address")
			return nil, nil
		},
	}
	resp, err := NewService(repo).Suggest(context.Background(), addr, 5)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(resp.Wallets) != 1 {
		t.Fatalf("wallets = %d, want 1", len(resp.Wallets))
	}
	w := resp.Wallets[0]
	if w.Match != WalletMatchExactAddress {
		t.Fatalf("match = %q", w.Match)
	}
	if w.Venue != "hyperliquid" {
		t.Fatalf("primary venue = %q, want hyperliquid", w.Venue)
	}
	if len(w.Venues) != 2 || w.Venues[0].Code != "hyperliquid" || w.Venues[1].Code != "binance" {
		t.Fatalf("venues = %+v", w.Venues)
	}
	if resp.Markets == nil || len(resp.Markets) != 0 {
		t.Fatalf("markets = %+v, want empty", resp.Markets)
	}
}

func TestService_Suggest_DedupesWalletByAddress(t *testing.T) {
	addr := "0xabc123"
	repo := &fakeRepo{
		walletT1: func(context.Context, NormalizedQuery, int) ([]WalletResult, error) {
			return []WalletResult{
				{Address: addr, Venue: "binance", VenueName: "Binance", Score: 900},
				{Address: addr, Venue: "hyperliquid", VenueName: "Hyperliquid", Score: 900},
			}, nil
		},
		marketT1: func(context.Context, NormalizedQuery, int) ([]MarketResult, error) {
			return []MarketResult{
				{VenueID: uuid.New(), Venue: "binance", VenueName: "Binance", Market: "AAA", Score: 1000},
				{VenueID: uuid.New(), Venue: "binance", VenueName: "Binance", Market: "BBB", Score: 1000},
				{VenueID: uuid.New(), Venue: "binance", VenueName: "Binance", Market: "CCC", Score: 1000},
			}, nil
		},
	}
	resp, err := NewService(repo).Suggest(context.Background(), "ab", 5)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(resp.Wallets) != 1 {
		t.Fatalf("wallets = %d, want 1", len(resp.Wallets))
	}
	w := resp.Wallets[0]
	if w.Venue != "hyperliquid" {
		t.Fatalf("primary venue = %q", w.Venue)
	}
	if len(w.Venues) != 2 {
		t.Fatalf("venues = %d, want 2", len(w.Venues))
	}
	if w.Match != WalletMatchAddressPrefix {
		t.Fatalf("match = %q", w.Match)
	}
	if repo.walletT2Calls != 0 {
		t.Fatalf("fuzzy calls = %d, want 0 for 2-char query", repo.walletT2Calls)
	}
}

func TestService_Suggest_FuzzyFallbackAndExclusions(t *testing.T) {
	marketID1 := uuid.New()
	marketID2 := uuid.New()
	repo := &fakeRepo{
		walletT1: func(context.Context, NormalizedQuery, int) ([]WalletResult, error) {
			return []WalletResult{{Address: "0xabc", Venue: "hyperliquid", VenueName: "Hyperliquid", Score: 900}}, nil
		},
		walletT2: func(_ context.Context, _ NormalizedQuery, limit int, exclude []string) ([]WalletResult, error) {
			return []WalletResult{{Address: "0xfuzzy", Venue: "binance", VenueName: "Binance", Score: 400}}, nil
		},
		marketT1: func(context.Context, NormalizedQuery, int) ([]MarketResult, error) {
			return []MarketResult{{VenueID: marketID1, Venue: "hyperliquid", VenueName: "Hyperliquid", Market: "BTC", Score: 1000}}, nil
		},
		marketT2: func(_ context.Context, _ NormalizedQuery, limit int, exclude []MarketKey) ([]MarketResult, error) {
			return []MarketResult{{VenueID: marketID2, Venue: "binance", VenueName: "Binance", Market: "ETH", Score: 450}}, nil
		},
	}
	resp, err := NewService(repo).Suggest(context.Background(), "bitcon", 5)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if repo.walletT2Calls != 1 || repo.marketT2Calls != 1 {
		t.Fatalf("fuzzy calls wallet/market = %d/%d, want 1/1", repo.walletT2Calls, repo.marketT2Calls)
	}
	if repo.walletT2Limit != 4 || repo.marketT2Limit != 4 {
		t.Fatalf("fuzzy limits = %d/%d, want 4/4", repo.walletT2Limit, repo.marketT2Limit)
	}
	if len(repo.walletT2Exclude) != 1 || repo.walletT2Exclude[0] != "0xabc" {
		t.Fatalf("wallet exclude = %+v", repo.walletT2Exclude)
	}
	if len(repo.marketT2Exclude) != 1 || repo.marketT2Exclude[0].Market != "BTC" {
		t.Fatalf("market exclude = %+v", repo.marketT2Exclude)
	}
	if len(resp.Wallets) != 2 || resp.Wallets[1].Match != WalletMatchFuzzy {
		t.Fatalf("wallets = %+v", resp.Wallets)
	}
	if len(resp.Markets) != 2 || resp.Markets[1].Match != MarketMatchFuzzy {
		t.Fatalf("markets = %+v", resp.Markets)
	}
}

func TestService_Suggest_NoFuzzyWhenTier1HasThree(t *testing.T) {
	repo := &fakeRepo{
		walletT1: func(context.Context, NormalizedQuery, int) ([]WalletResult, error) {
			return []WalletResult{
				{Address: "0xa1", Venue: "binance", Score: 900},
				{Address: "0xa2", Venue: "binance", Score: 900},
				{Address: "0xa3", Venue: "binance", Score: 900},
			}, nil
		},
		walletT2: func(context.Context, NormalizedQuery, int, []string) ([]WalletResult, error) {
			t.Fatal("wallet fuzzy should not run")
			return nil, nil
		},
		marketT1: func(context.Context, NormalizedQuery, int) ([]MarketResult, error) {
			return []MarketResult{
				{VenueID: uuid.New(), Venue: "binance", Market: "AAA", Score: 1000},
				{VenueID: uuid.New(), Venue: "binance", Market: "BBB", Score: 1000},
				{VenueID: uuid.New(), Venue: "binance", Market: "CCC", Score: 1000},
			}, nil
		},
		marketT2: func(context.Context, NormalizedQuery, int, []MarketKey) ([]MarketResult, error) {
			t.Fatal("market fuzzy should not run")
			return nil, nil
		},
	}
	resp, err := NewService(repo).Suggest(context.Background(), "btc", 5)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(resp.Wallets) != 3 || len(resp.Markets) != 3 {
		t.Fatalf("wallets/markets = %d/%d, want 3/3", len(resp.Wallets), len(resp.Markets))
	}
}

func TestService_Suggest_ClampsLimitAndTruncates(t *testing.T) {
	wallets := make([]WalletResult, 0, 15)
	markets := make([]MarketResult, 0, 15)
	for i := 0; i < 15; i++ {
		wallets = append(wallets, WalletResult{
			Address: "0x" + strings.Repeat("a", 1) + string(rune('a'+i)),
			Venue:   "binance",
			Score:   900,
		})
		markets = append(markets, MarketResult{
			VenueID: uuid.New(),
			Venue:   "binance",
			Market:  "M" + string(rune('A'+i)),
			Score:   1000,
		})
	}
	repo := &fakeRepo{
		walletT1: func(context.Context, NormalizedQuery, int) ([]WalletResult, error) { return wallets, nil },
		marketT1: func(context.Context, NormalizedQuery, int) ([]MarketResult, error) { return markets, nil },
	}
	resp, err := NewService(repo).Suggest(context.Background(), "abcd", 99)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(resp.Wallets) != MaxLimit || len(resp.Markets) != MaxLimit {
		t.Fatalf("result length = %d/%d, want %d", len(resp.Wallets), len(resp.Markets), MaxLimit)
	}
	if repo.walletT1Limit != 30 || repo.marketT1Limit != 30 {
		t.Fatalf("candidate limits = %d/%d, want 30/30", repo.walletT1Limit, repo.marketT1Limit)
	}
}

func TestService_Suggest_RepositoryErrorWrapped(t *testing.T) {
	repo := &fakeRepo{
		walletT1: func(context.Context, NormalizedQuery, int) ([]WalletResult, error) {
			return nil, errors.New("boom")
		},
	}
	_, err := NewService(repo).Suggest(context.Background(), "btc", 5)
	if err == nil {
		t.Fatal("expected error")
	}
	appErr := domain.GetAppError(err)
	if appErr.Code != domain.ErrCodeInternalServer {
		t.Fatalf("code = %s, want %s", appErr.Code, domain.ErrCodeInternalServer)
	}
}

func TestDedupeMarkets_MergesWatchedAndFields(t *testing.T) {
	id := uuid.New()
	rows := []MarketResult{
		{VenueID: id, Venue: "binance", VenueName: "Binance", Market: "BTCUSDT", Score: 1000},
		{VenueID: id, Venue: "binance", VenueName: "Binance", Market: "BTCUSDT", Score: 600, Watched: true, BaseAsset: strPtr("BTC")},
	}
	out := dedupeMarkets(rows)
	if len(out) != 1 {
		t.Fatalf("len = %d, want 1", len(out))
	}
	if !out[0].Watched {
		t.Fatal("watched should be OR-merged")
	}
	if out[0].Score != 1000 || out[0].Match != MarketMatchExactSymbol {
		t.Fatalf("score/match = %v/%q", out[0].Score, out[0].Match)
	}
	if out[0].BaseAsset == nil || *out[0].BaseAsset != "BTC" {
		t.Fatalf("base asset = %v", out[0].BaseAsset)
	}
}

func TestSortWallets_HyperliquidFirstOnTie(t *testing.T) {
	wallets := []WalletResult{
		{Address: "0xaaa", Venue: "binance", Score: 900},
		{Address: "0xbbb", Venue: "hyperliquid", Score: 900},
	}
	sortWallets(wallets)
	if wallets[0].Venue != "hyperliquid" {
		t.Fatalf("first venue = %q, want hyperliquid", wallets[0].Venue)
	}
}

func TestSortMarkets_WatchedBeforeVenueOnTie(t *testing.T) {
	markets := []MarketResult{
		{VenueID: uuid.New(), Venue: "hyperliquid", Market: "AAA", Score: 850, Watched: false},
		{VenueID: uuid.New(), Venue: "binance", Market: "BBB", Score: 850, Watched: true},
	}
	sortMarkets(markets)
	if !markets[0].Watched {
		t.Fatalf("first market = %+v, want watched first", markets[0])
	}
}
