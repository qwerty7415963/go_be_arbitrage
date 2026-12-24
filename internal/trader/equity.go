package trader

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

// EquityPoint is one account-value sample (mark-to-market: realized plus
// open-position value — the only source that sees unrealized performance).
type EquityPoint struct {
	Time  time.Time
	Value float64
}

// PortfolioFetcher is the venue equity seam: account-value histories keyed by
// upstream window name (day/week/month/allTime; perp* variants ignored).
type PortfolioFetcher interface {
	FetchPortfolio(ctx context.Context, address string) (map[string][]EquityPoint, error)
}

// EquityDay is one aggregated UTC day for trader_equity_daily. Net cash flow
// (deposits/withdrawals) is unknowable from account-value history alone, so
// it stays NULL and daily return is the simple configured formula
// end/start-1 (nil when start is 0); both conflate cash flows by design
// (spec fixture J documents the same limitation).
type EquityDay struct {
	Date        time.Time
	StartEquity *float64
	EndEquity   *float64
	PeakEquity  *float64
	DailyReturn *float64
	// Perp-only series (spot excluded), stored alongside the combined series.
	StartEquityPerp *float64
	EndEquityPerp   *float64
	PeakEquityPerp  *float64
	DailyReturnPerp *float64
}

// AggregateEquityDaily folds samples into per-UTC-day rows: start = first
// sample of the day, end = last, peak = max (spec BE-021).
func AggregateEquityDaily(points []EquityPoint) map[string]EquityDay {
	byDay := map[string][]EquityPoint{}
	for _, p := range points {
		key := p.Time.UTC().Truncate(24 * time.Hour).Format("2006-01-02")
		byDay[key] = append(byDay[key], p)
	}
	out := map[string]EquityDay{}
	for key, pts := range byDay {
		sort.SliceStable(pts, func(i, j int) bool { return pts[i].Time.Before(pts[j].Time) })
		day, _ := time.Parse("2006-01-02", key)
		d := EquityDay{Date: day.UTC()}
		peak := pts[0].Value
		for _, p := range pts {
			if p.Value > peak {
				peak = p.Value
			}
		}
		s, e := pts[0].Value, pts[len(pts)-1].Value
		d.StartEquity, d.EndEquity, d.PeakEquity = &s, &e, &peak
		if s != 0 {
			r := e/s - 1
			d.DailyReturn = &r
		}
		out[key] = d
	}
	return out
}

// MaxDrawdownPct computes peak-to-trough decline in percent over an ordered
// equity curve (spec BE-022: 100→120→90 = 25%). Nil when empty; 0 when the
// curve never declines.
func MaxDrawdownPct(values []float64) *float64 {
	if len(values) == 0 {
		return nil
	}
	peak := values[0]
	maxDD := 0.0
	for _, v := range values[1:] {
		if v > peak {
			peak = v
		}
		if peak > 0 {
			if dd := (peak - v) / peak * 100; dd > maxDD {
				maxDD = dd
			}
		}
	}
	return &maxDD
}

// UpsertEquityDaily replaces one equity day row (idempotent recompute).
func (r *Repository) UpsertEquityDaily(ctx context.Context, venueID uuid.UUID, addr string, day EquityDay) error {
	_, err := r.pool.Exec(ctx, `
		INSERT INTO trader_equity_daily
			(venue_id, wallet_address, stat_date, start_equity, end_equity,
			 peak_equity, net_cash_flow, daily_return,
			 start_equity_perp, end_equity_perp, peak_equity_perp, daily_return_perp)
		VALUES ($1,$2,$3,$4,$5,$6,NULL,$7,$8,$9,$10,$11)
		ON CONFLICT (venue_id, wallet_address, stat_date) DO UPDATE SET
			start_equity = EXCLUDED.start_equity, end_equity = EXCLUDED.end_equity,
			peak_equity = EXCLUDED.peak_equity, daily_return = EXCLUDED.daily_return,
			start_equity_perp = EXCLUDED.start_equity_perp,
			end_equity_perp = EXCLUDED.end_equity_perp,
			peak_equity_perp = EXCLUDED.peak_equity_perp,
			daily_return_perp = EXCLUDED.daily_return_perp,
			updated_at = NOW()`,
		venueID, addr, day.Date.Format("2006-01-02"),
		day.StartEquity, day.EndEquity, day.PeakEquity, day.DailyReturn,
		day.StartEquityPerp, day.EndEquityPerp, day.PeakEquityPerp, day.DailyReturnPerp)
	return err
}

// ListEquityDaily returns end-equity values in [from, to] oldest-first for
// drawdown computation (nil entries for missing days are skipped by callers:
// drawdown runs on stored days only, documented).
func (r *Repository) ListEquityDaily(ctx context.Context, venueID uuid.UUID, addr string, from, to time.Time) ([]float64, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT end_equity FROM trader_equity_daily
		WHERE venue_id = $1 AND wallet_address = $2
		  AND stat_date >= $3 AND stat_date <= $4 AND end_equity IS NOT NULL
		ORDER BY stat_date ASC`,
		venueID, addr, from.Format("2006-01-02"), to.Format("2006-01-02"))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []float64
	for rows.Next() {
		var v float64
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// EquityDailyRow is one stored equity day for the performance tab (§1.7).
type EquityDailyRow struct {
	Date            time.Time
	EndEquity       *float64
	DailyReturn     *float64
	EndEquityPerp   *float64
	DailyReturnPerp *float64
}

// EquityIntradayPoint is one stored intraday sample (migration 000040).
type EquityIntradayPoint struct {
	VenueID          uuid.UUID
	WalletAddress    string
	SampledAt        time.Time
	AccountValue     *float64
	AccountValuePerp *float64
}

// UpsertEquityIntraday replaces one intraday sample (idempotent).
func (r *Repository) UpsertEquityIntraday(ctx context.Context, venueID uuid.UUID, addr string, sampledAt time.Time, accountValue, accountValuePerp *float64) error {
	_, err := r.pool.Exec(ctx, `
		INSERT INTO trader_equity_intraday (venue_id, wallet_address, sampled_at, account_value, account_value_perp)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (venue_id, wallet_address, sampled_at) DO UPDATE SET
			account_value = EXCLUDED.account_value,
			account_value_perp = EXCLUDED.account_value_perp`,
		venueID, strings.ToLower(strings.TrimSpace(addr)), sampledAt.UTC(), accountValue, accountValuePerp)
	return err
}

// UpsertEquityIntradayBatch upserts intraday samples in chunks of 500 (one
// statement per chunk). Duplicate timestamps keep the last input sample.
func (r *Repository) UpsertEquityIntradayBatch(ctx context.Context, venueID uuid.UUID, addr string, samples []EquityIntradayPoint) error {
	if len(samples) == 0 {
		return nil
	}
	normAddr := strings.ToLower(strings.TrimSpace(addr))
	type key struct{ at time.Time }
	lastIdx := make(map[key]int, len(samples))
	for i, p := range samples {
		lastIdx[key{p.SampledAt.UTC().Truncate(time.Microsecond)}] = i
	}
	unique := make([]EquityIntradayPoint, 0, len(lastIdx))
	for i, p := range samples {
		if lastIdx[key{p.SampledAt.UTC().Truncate(time.Microsecond)}] == i {
			unique = append(unique, p)
		}
	}
	for start := 0; start < len(unique); start += batchChunkSize {
		end := start + batchChunkSize
		if end > len(unique) {
			end = len(unique)
		}
		chunk := unique[start:end]
		n := len(chunk)
		times := make([]time.Time, n)
		vals := make([]*float64, n)
		perpVals := make([]*float64, n)
		for i, p := range chunk {
			times[i] = p.SampledAt.UTC().Truncate(time.Microsecond)
			vals[i] = p.AccountValue
			perpVals[i] = p.AccountValuePerp
		}
		if _, err := r.pool.Exec(ctx, `
			INSERT INTO trader_equity_intraday
				(venue_id, wallet_address, sampled_at, account_value, account_value_perp)
			SELECT $1, $2, t.sampled_at, t.account_value::numeric, t.account_value_perp::numeric
			FROM UNNEST($3::timestamptz[], $4::float8[], $5::float8[])
				AS t(sampled_at, account_value, account_value_perp)
			ON CONFLICT (venue_id, wallet_address, sampled_at) DO UPDATE SET
				account_value = EXCLUDED.account_value,
				account_value_perp = EXCLUDED.account_value_perp`,
			venueID, normAddr, times, vals, perpVals); err != nil {
			return err
		}
	}
	return nil
}

// UpsertEquityDailyBatch upserts daily equity rows in chunks of 500 (one
// statement per chunk). Duplicate dates keep the last input row.
func (r *Repository) UpsertEquityDailyBatch(ctx context.Context, venueID uuid.UUID, addr string, days []EquityDay) error {
	if len(days) == 0 {
		return nil
	}
	type key struct{ date string }
	lastIdx := make(map[key]int, len(days))
	for i, d := range days {
		lastIdx[key{d.Date.UTC().Truncate(24 * time.Hour).Format("2006-01-02")}] = i
	}
	unique := make([]EquityDay, 0, len(lastIdx))
	for i, d := range days {
		if lastIdx[key{d.Date.UTC().Truncate(24 * time.Hour).Format("2006-01-02")}] == i {
			unique = append(unique, d)
		}
	}
	for start := 0; start < len(unique); start += batchChunkSize {
		end := start + batchChunkSize
		if end > len(unique) {
			end = len(unique)
		}
		chunk := unique[start:end]
		n := len(chunk)
		dates := make([]string, n)
		starts := make([]*float64, n)
		ends := make([]*float64, n)
		peaks := make([]*float64, n)
		returns := make([]*float64, n)
		perpStarts := make([]*float64, n)
		perpEnds := make([]*float64, n)
		perpPeaks := make([]*float64, n)
		perpReturns := make([]*float64, n)
		for i, d := range chunk {
			dates[i] = d.Date.UTC().Truncate(24 * time.Hour).Format("2006-01-02")
			starts[i] = d.StartEquity
			ends[i] = d.EndEquity
			peaks[i] = d.PeakEquity
			returns[i] = d.DailyReturn
			perpStarts[i] = d.StartEquityPerp
			perpEnds[i] = d.EndEquityPerp
			perpPeaks[i] = d.PeakEquityPerp
			perpReturns[i] = d.DailyReturnPerp
		}
		if _, err := r.pool.Exec(ctx, `
			INSERT INTO trader_equity_daily
				(venue_id, wallet_address, stat_date, start_equity, end_equity,
				 peak_equity, net_cash_flow, daily_return,
				 start_equity_perp, end_equity_perp, peak_equity_perp, daily_return_perp)
			SELECT $1, $2, t.stat_date::date, t.start_equity::numeric, t.end_equity::numeric,
			       t.peak_equity::numeric, NULL, t.daily_return::numeric,
			       t.start_equity_perp::numeric, t.end_equity_perp::numeric,
			       t.peak_equity_perp::numeric, t.daily_return_perp::numeric
			FROM UNNEST($3::text[], $4::float8[], $5::float8[], $6::float8[], $7::float8[],
			            $8::float8[], $9::float8[], $10::float8[], $11::float8[])
				AS t(stat_date, start_equity, end_equity, peak_equity, daily_return,
				     start_equity_perp, end_equity_perp, peak_equity_perp, daily_return_perp)
			ON CONFLICT (venue_id, wallet_address, stat_date) DO UPDATE SET
				start_equity = EXCLUDED.start_equity, end_equity = EXCLUDED.end_equity,
				peak_equity = EXCLUDED.peak_equity, daily_return = EXCLUDED.daily_return,
				start_equity_perp = EXCLUDED.start_equity_perp,
				end_equity_perp = EXCLUDED.end_equity_perp,
				peak_equity_perp = EXCLUDED.peak_equity_perp,
				daily_return_perp = EXCLUDED.daily_return_perp,
				updated_at = NOW()`,
			venueID, addr, dates, starts, ends, peaks, returns,
			perpStarts, perpEnds, perpPeaks, perpReturns); err != nil {
			return err
		}
	}
	return nil
}

// ListEquityIntraday returns stored intraday samples for the given wallets in
// [from, to], oldest-first.
func (r *Repository) ListEquityIntraday(ctx context.Context, venueID uuid.UUID, addrs []string, from, to time.Time) ([]EquityIntradayPoint, error) {
	if len(addrs) == 0 {
		return nil, nil
	}
	norm := make([]string, 0, len(addrs))
	for _, a := range addrs {
		norm = append(norm, strings.ToLower(strings.TrimSpace(a)))
	}
	rows, err := r.pool.Query(ctx, `
		SELECT venue_id, wallet_address, sampled_at, account_value, account_value_perp
		FROM trader_equity_intraday
		WHERE venue_id = $1 AND wallet_address = ANY($2)
		  AND sampled_at >= $3 AND sampled_at <= $4
		ORDER BY sampled_at ASC`,
		venueID, norm, from.UTC(), to.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EquityIntradayPoint{}
	for rows.Next() {
		var p EquityIntradayPoint
		if err := rows.Scan(&p.VenueID, &p.WalletAddress, &p.SampledAt, &p.AccountValue, &p.AccountValuePerp); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ListEquityDailyRows returns dated equity points in [from, to] oldest-first
// for GET .../performance (contract §1.7 equity array).
func (r *Repository) ListEquityDailyRows(ctx context.Context, venueID uuid.UUID, addr string, from, to time.Time) ([]EquityDailyRow, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT stat_date, end_equity, daily_return, end_equity_perp, daily_return_perp
		FROM trader_equity_daily
		WHERE venue_id = $1 AND wallet_address = $2
		  AND stat_date >= $3 AND stat_date <= $4
		ORDER BY stat_date ASC`,
		venueID, addr, from.Format("2006-01-02"), to.Format("2006-01-02"))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EquityDailyRow{}
	for rows.Next() {
		var row EquityDailyRow
		if err := rows.Scan(&row.Date, &row.EndEquity, &row.DailyReturn, &row.EndEquityPerp, &row.DailyReturnPerp); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}
