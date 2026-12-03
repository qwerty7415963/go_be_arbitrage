package search

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Repository struct {
	pool *pgxpool.Pool
}

func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{pool: pool}
}

const walletTier1SQL = `
SELECT r.venue_id, v.code, v.name, r.wallet_address, r.display_name,
	CASE
		WHEN $1 <> '' AND r.wallet_address = $1 THEN 1000
		WHEN $1 <> '' AND r.wallet_address LIKE $1 || '%' THEN 900
		WHEN lower(r.display_name) = $2 THEN 800
		WHEN lower(r.display_name) LIKE $2 || '%' THEN 700
		WHEN lower(r.display_name) LIKE '%' || $2 || '%' THEN 600
		ELSE 0
	END::float8 AS score
FROM trader_registry r
JOIN venues v ON v.id = r.venue_id
WHERE v.status = 'ACTIVE'
	AND (
		($1 <> '' AND r.wallet_address LIKE $1 || '%')
		OR lower(r.display_name) LIKE '%' || $2 || '%'
	)
ORDER BY score DESC, v.code ASC
LIMIT $3`

const walletTier2SQL = `
SELECT r.venue_id, v.code, v.name, r.wallet_address, r.display_name,
	(similarity(lower(r.display_name), $1) * 500)::float8 AS score
FROM trader_registry r
JOIN venues v ON v.id = r.venue_id
WHERE v.status = 'ACTIVE'
	AND r.display_name IS NOT NULL
	AND lower(r.display_name) % $1
	AND NOT (r.wallet_address = ANY(COALESCE($2::text[], '{}'::text[])))
ORDER BY score DESC, v.code ASC
LIMIT $3`

const marketCandidatesCTE = `
WITH candidates AS (
	SELECT vi.venue_id, v.code AS venue_code, v.name AS venue_name,
		vi.venue_symbol AS market,
		i.base_asset, i.canonical_symbol, i.instrument_type,
		FALSE AS watched
	FROM venue_instruments vi
	JOIN venues v ON v.id = vi.venue_id
	JOIN instruments i ON i.id = vi.instrument_id
	WHERE vi.status = 'ACTIVE'
		AND v.status = 'ACTIVE'
		AND i.instrument_type = 'PERP'
	UNION ALL
	SELECT wm.venue_id, v.code, v.name, wm.market,
		i.base_asset, i.canonical_symbol, i.instrument_type,
		TRUE AS watched
	FROM watched_markets wm
	JOIN venues v ON v.id = wm.venue_id
	LEFT JOIN venue_instruments vi2
		ON vi2.venue_id = wm.venue_id AND vi2.venue_symbol = wm.market
	LEFT JOIN instruments i ON i.id = vi2.instrument_id
	WHERE v.status = 'ACTIVE'
)`

const marketTier1SQL = marketCandidatesCTE + `
SELECT venue_id, venue_code, venue_name, market, base_asset, canonical_symbol,
	instrument_type, watched,
	CASE
		WHEN lower(market) = $1 THEN 1000
		WHEN lower(base_asset) = $1 THEN 950
		WHEN lower(canonical_symbol) = $1 THEN 900
		WHEN lower(market) LIKE $1 || '%' THEN 850
		WHEN lower(base_asset) LIKE $1 || '%' THEN 800
		WHEN lower(canonical_symbol) LIKE $1 || '%' THEN 750
		WHEN lower(market) LIKE '%' || $1 || '%'
			OR lower(base_asset) LIKE '%' || $1 || '%'
			OR lower(canonical_symbol) LIKE '%' || $1 || '%' THEN 600
		ELSE 0
	END::float8 AS score
FROM candidates
WHERE lower(market) LIKE '%' || $1 || '%'
	OR lower(base_asset) LIKE '%' || $1 || '%'
	OR lower(canonical_symbol) LIKE '%' || $1 || '%'
ORDER BY score DESC, watched DESC, (venue_code = 'hyperliquid') DESC,
	length(market) ASC, market ASC, venue_code ASC
LIMIT $2`

const marketTier2SQL = marketCandidatesCTE + `
SELECT venue_id, venue_code, venue_name, market, base_asset, canonical_symbol,
	instrument_type, watched,
	(GREATEST(
		similarity(lower(market), $1),
		COALESCE(similarity(lower(base_asset), $1), 0),
		COALESCE(similarity(lower(canonical_symbol), $1), 0)
	) * 500)::float8 AS score
FROM candidates
WHERE (
		lower(market) % $1
		OR lower(base_asset) % $1
		OR lower(canonical_symbol) % $1
	)
	AND NOT EXISTS (
		SELECT 1
		FROM unnest(
			COALESCE($2::uuid[], '{}'::uuid[]),
			COALESCE($3::text[], '{}'::text[])
		) AS ex(venue_id, market)
		WHERE ex.venue_id = candidates.venue_id AND ex.market = candidates.market
	)
ORDER BY score DESC, watched DESC, (venue_code = 'hyperliquid') DESC,
	length(market) ASC, market ASC, venue_code ASC
LIMIT $4`

func (r *Repository) WalletCandidatesTier1(ctx context.Context, q NormalizedQuery, limit int) ([]WalletResult, error) {
	return r.queryWallets(ctx, walletTier1SQL, q.Address, q.Lower, limit)
}

func (r *Repository) WalletCandidatesFuzzy(ctx context.Context, q NormalizedQuery, limit int, exclude []string) ([]WalletResult, error) {
	return r.queryWallets(ctx, walletTier2SQL, q.Lower, exclude, limit)
}

func (r *Repository) queryWallets(ctx context.Context, query string, args ...any) ([]WalletResult, error) {
	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []WalletResult{}
	for rows.Next() {
		var w WalletResult
		if err := rows.Scan(&w.VenueID, &w.Venue, &w.VenueName, &w.Address, &w.DisplayName, &w.Score); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *Repository) MarketCandidatesTier1(ctx context.Context, q NormalizedQuery, limit int) ([]MarketResult, error) {
	return r.queryMarkets(ctx, marketTier1SQL, q.Lower, limit)
}

func (r *Repository) MarketCandidatesFuzzy(ctx context.Context, q NormalizedQuery, limit int, exclude []MarketKey) ([]MarketResult, error) {
	venueIDs := make([]uuid.UUID, len(exclude))
	markets := make([]string, len(exclude))
	for i, k := range exclude {
		venueIDs[i] = k.VenueID
		markets[i] = k.Market
	}
	return r.queryMarkets(ctx, marketTier2SQL, q.Lower, venueIDs, markets, limit)
}

func (r *Repository) queryMarkets(ctx context.Context, query string, args ...any) ([]MarketResult, error) {
	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []MarketResult{}
	for rows.Next() {
		var m MarketResult
		if err := rows.Scan(
			&m.VenueID, &m.Venue, &m.VenueName, &m.Market,
			&m.BaseAsset, &m.CanonicalSymbol, &m.InstrumentType,
			&m.Watched, &m.Score,
		); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
