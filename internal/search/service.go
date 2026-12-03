package search

import (
	"context"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
)

type Searcher interface {
	WalletCandidatesTier1(ctx context.Context, q NormalizedQuery, limit int) ([]WalletResult, error)
	WalletCandidatesFuzzy(ctx context.Context, q NormalizedQuery, limit int, exclude []string) ([]WalletResult, error)
	MarketCandidatesTier1(ctx context.Context, q NormalizedQuery, limit int) ([]MarketResult, error)
	MarketCandidatesFuzzy(ctx context.Context, q NormalizedQuery, limit int, exclude []MarketKey) ([]MarketResult, error)
}

type Service struct {
	repo Searcher
}

func NewService(repo Searcher) *Service {
	return &Service{repo: repo}
}

func (s *Service) Suggest(ctx context.Context, raw string, limit int) (SuggestResponse, error) {
	n := Normalize(raw)
	resp := EmptySuggestResponse(n.Raw)

	if n.TooLong() {
		return resp, domain.NewError(domain.ErrCodeValidation, "query too long")
	}
	if n.TooShort() {
		return resp, nil
	}

	limit = ClampLimit(limit)
	candidateLimit := candidateFetchLimit(limit)

	if n.IsFullAddress {
		candidates, err := s.repo.WalletCandidatesTier1(ctx, n, candidateLimit)
		if err != nil {
			return resp, wrapSearchError(err)
		}
		wallets := dedupeWallets(exactWallets(candidates))
		sortWallets(wallets)
		resp.Wallets = truncateWallets(wallets, limit)
		return resp, nil
	}

	walletCandidates, err := s.repo.WalletCandidatesTier1(ctx, n, candidateLimit)
	if err != nil {
		return resp, wrapSearchError(err)
	}
	wallets := dedupeWallets(walletCandidates)
	if shouldRunFuzzy(n, len(wallets)) {
		remaining := limit - len(wallets)
		if remaining > 0 {
			fuzzy, ferr := s.repo.WalletCandidatesFuzzy(ctx, n, remaining, walletAddresses(wallets))
			if ferr != nil {
				return resp, wrapSearchError(ferr)
			}
			wallets = dedupeWallets(append(wallets, fuzzy...))
		}
	}
	sortWallets(wallets)
	resp.Wallets = truncateWallets(wallets, limit)

	marketCandidates, err := s.repo.MarketCandidatesTier1(ctx, n, candidateLimit)
	if err != nil {
		return resp, wrapSearchError(err)
	}
	markets := dedupeMarkets(marketCandidates)
	if shouldRunFuzzy(n, len(markets)) {
		remaining := limit - len(markets)
		if remaining > 0 {
			fuzzy, ferr := s.repo.MarketCandidatesFuzzy(ctx, n, remaining, marketKeys(markets))
			if ferr != nil {
				return resp, wrapSearchError(ferr)
			}
			markets = dedupeMarkets(append(markets, fuzzy...))
		}
	}
	sortMarkets(markets)
	resp.Markets = truncateMarkets(markets, limit)

	return resp, nil
}

func candidateFetchLimit(limit int) int {
	n := limit * 3
	if n < 10 {
		n = 10
	}
	return n
}

func shouldRunFuzzy(q NormalizedQuery, tier1Count int) bool {
	return !q.IsFullAddress &&
		utf8.RuneCountInString(q.Compact) >= FuzzyMinQueryLen &&
		tier1Count < FuzzyMinResults
}

func wrapSearchError(err error) error {
	if err == nil {
		return nil
	}
	if domain.IsAppError(err) {
		return err
	}
	return domain.WrapError(domain.ErrCodeInternalServer, "search failed", err)
}

func exactWallets(rows []WalletResult) []WalletResult {
	out := make([]WalletResult, 0, len(rows))
	for _, row := range rows {
		if row.Score >= 1000 {
			out = append(out, row)
		}
	}
	return out
}

type walletVenueEntry struct {
	code  string
	name  string
	score float64
}

type walletGroup struct {
	address     string
	displayName *string
	matchScore  float64
	venues      []walletVenueEntry
}

func dedupeWallets(rows []WalletResult) []WalletResult {
	groups := make([]walletGroup, 0, len(rows))
	index := make(map[string]int, len(rows))

	for _, row := range rows {
		addr := strings.ToLower(row.Address)
		if addr == "" {
			continue
		}
		gi, ok := index[addr]
		if !ok {
			gi = len(groups)
			index[addr] = gi
			groups = append(groups, walletGroup{address: addr})
		}
		g := &groups[gi]
		if row.Score > g.matchScore {
			g.matchScore = row.Score
			if row.DisplayName != nil {
				g.displayName = row.DisplayName
			}
		} else if g.displayName == nil && row.DisplayName != nil {
			g.displayName = row.DisplayName
		}

		found := false
		for i := range g.venues {
			if g.venues[i].code == row.Venue {
				if row.Score > g.venues[i].score {
					g.venues[i].score = row.Score
					g.venues[i].name = row.VenueName
				}
				found = true
				break
			}
		}
		if !found {
			g.venues = append(g.venues, walletVenueEntry{
				code:  row.Venue,
				name:  row.VenueName,
				score: row.Score,
			})
		}
	}

	out := make([]WalletResult, 0, len(groups))
	for _, g := range groups {
		if len(g.venues) == 0 {
			continue
		}
		sort.SliceStable(g.venues, func(i, j int) bool {
			hi := g.venues[i].code == HyperliquidVenue
			hj := g.venues[j].code == HyperliquidVenue
			if hi != hj {
				return hi
			}
			if g.venues[i].score != g.venues[j].score {
				return g.venues[i].score > g.venues[j].score
			}
			return g.venues[i].code < g.venues[j].code
		})
		primary := g.venues[0]
		venues := make([]VenueOption, 0, len(g.venues))
		for _, ve := range g.venues {
			venues = append(venues, VenueOption{Code: ve.code, Name: ve.name})
		}
		out = append(out, WalletResult{
			Address:     g.address,
			DisplayName: g.displayName,
			Venue:       primary.code,
			Venues:      venues,
			Match:       walletMatchForScore(g.matchScore),
			Score:       g.matchScore,
		})
	}
	return out
}

func walletMatchForScore(score float64) string {
	switch {
	case score >= 1000:
		return WalletMatchExactAddress
	case score >= 900:
		return WalletMatchAddressPrefix
	case score >= 600:
		return WalletMatchDisplayName
	default:
		return WalletMatchFuzzy
	}
}

func walletAddresses(wallets []WalletResult) []string {
	out := make([]string, 0, len(wallets))
	for _, w := range wallets {
		out = append(out, w.Address)
	}
	return out
}

func dedupeMarkets(rows []MarketResult) []MarketResult {
	groups := make([]MarketResult, 0, len(rows))
	index := make(map[MarketKey]int, len(rows))

	for _, row := range rows {
		key := MarketKey{VenueID: row.VenueID, Market: row.Market}
		gi, ok := index[key]
		if !ok {
			gi = len(groups)
			index[key] = gi
			r := row
			r.Match = marketMatchForScore(r.Score)
			groups = append(groups, r)
			continue
		}
		g := &groups[gi]
		if row.Score > g.Score {
			g.Score = row.Score
			g.Match = marketMatchForScore(row.Score)
		}
		g.Watched = g.Watched || row.Watched
		if g.BaseAsset == nil && row.BaseAsset != nil {
			g.BaseAsset = row.BaseAsset
		}
		if g.CanonicalSymbol == nil && row.CanonicalSymbol != nil {
			g.CanonicalSymbol = row.CanonicalSymbol
		}
		if g.InstrumentType == nil && row.InstrumentType != nil {
			g.InstrumentType = row.InstrumentType
		}
	}
	return groups
}

func marketMatchForScore(score float64) string {
	switch {
	case score >= 1000:
		return MarketMatchExactSymbol
	case score >= 950:
		return MarketMatchBaseAsset
	case score >= 900:
		return MarketMatchExactSymbol
	case score >= 850:
		return MarketMatchSymbolPrefix
	case score >= 800:
		return MarketMatchBaseAsset
	case score >= 750:
		return MarketMatchSymbolPrefix
	case score >= 600:
		return MarketMatchContains
	default:
		return MarketMatchFuzzy
	}
}

func marketKeys(markets []MarketResult) []MarketKey {
	out := make([]MarketKey, 0, len(markets))
	for _, m := range markets {
		out = append(out, MarketKey{VenueID: m.VenueID, Market: m.Market})
	}
	return out
}

func sortWallets(wallets []WalletResult) {
	sort.SliceStable(wallets, func(i, j int) bool {
		a, b := wallets[i], wallets[j]
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		ah := a.Venue == HyperliquidVenue
		bh := b.Venue == HyperliquidVenue
		if ah != bh {
			return ah
		}
		al, bl := walletLabel(a), walletLabel(b)
		if len(al) != len(bl) {
			return len(al) < len(bl)
		}
		if al != bl {
			return al < bl
		}
		if a.Venue != b.Venue {
			return a.Venue < b.Venue
		}
		return a.Address < b.Address
	})
}

func walletLabel(w WalletResult) string {
	if w.DisplayName != nil {
		return strings.ToLower(*w.DisplayName)
	}
	return w.Address
}

func sortMarkets(markets []MarketResult) {
	sort.SliceStable(markets, func(i, j int) bool {
		a, b := markets[i], markets[j]
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if a.Watched != b.Watched {
			return a.Watched
		}
		ah := a.Venue == HyperliquidVenue
		bh := b.Venue == HyperliquidVenue
		if ah != bh {
			return ah
		}
		if len(a.Market) != len(b.Market) {
			return len(a.Market) < len(b.Market)
		}
		if a.Market != b.Market {
			return a.Market < b.Market
		}
		return a.Venue < b.Venue
	})
}

func truncateWallets(wallets []WalletResult, limit int) []WalletResult {
	if len(wallets) > limit {
		wallets = wallets[:limit]
	}
	if wallets == nil {
		return []WalletResult{}
	}
	return wallets
}

func truncateMarkets(markets []MarketResult, limit int) []MarketResult {
	if len(markets) > limit {
		markets = markets[:limit]
	}
	if markets == nil {
		return []MarketResult{}
	}
	return markets
}
