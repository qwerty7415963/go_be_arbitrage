//go:build integration

package trader

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/qwerty7415963/go_be_arbitrage/internal/database"
	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
)

type queryRecorder struct {
	mu      sync.Mutex
	queries []string
	onQuery func(sql string)
}

func (q *queryRecorder) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	q.mu.Lock()
	q.queries = append(q.queries, data.SQL)
	cb := q.onQuery
	q.mu.Unlock()
	if cb != nil {
		cb(data.SQL)
	}
	return ctx
}

func (q *queryRecorder) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (q *queryRecorder) reset() {
	q.mu.Lock()
	q.queries = nil
	q.mu.Unlock()
}

func (q *queryRecorder) count(substr string) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := 0
	for _, s := range q.queries {
		if strings.Contains(s, substr) {
			n++
		}
	}
	return n
}

func testPoolWithRecorder(t *testing.T, rec *queryRecorder) *pgxpool.Pool {
	t.Helper()
	host := os.Getenv("ARBITRAGE_DB_HOST")
	if host == "" {
		host = "localhost"
	}
	port := os.Getenv("ARBITRAGE_DB_PORT")
	if port == "" {
		port = "5433"
	}
	dsn := fmt.Sprintf("postgres://test:test@%s:%s/arbitrage_test?sslmode=disable", host, port)
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse config: %v", err)
	}
	cfg.ConnConfig.Tracer = rec
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("connect traced pool: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Fatalf("ping traced pool: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func newSeriesVenue(t *testing.T, pool *pgxpool.Pool, label string) (uuid.UUID, string) {
	t.Helper()
	code := strings.ToLower(fmt.Sprintf("perf-series-%s-%d", label, time.Now().UnixNano()))
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `
		INSERT INTO venues (code, name, venue_type)
		VALUES ($1, $2, 'PERP_DEX')`, code, "Perf Series Test Venue"); err != nil {
		t.Fatalf("insert venue: %v", err)
	}
	var id uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT id FROM venues WHERE code = $1`, code).Scan(&id); err != nil {
		t.Fatalf("lookup venue: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM trader_overview_series_snapshots WHERE venue_id = $1`, id)
		_, _ = pool.Exec(context.Background(), `DELETE FROM trader_overview_snapshots WHERE venue_id = $1`, id)
	})
	return id, code
}

func seedSeriesData(t *testing.T, pool *pgxpool.Pool, repo *Repository, venueID uuid.UUID) string {
	t.Helper()
	ctx := context.Background()
	addr := testAddr()
	cleanupAddrs(t, pool, venueID, addr)
	if _, _, err := repo.UpsertRegistry(ctx, venueID, addr, SourceLeaderboard, nil, nil); err != nil {
		t.Fatalf("registry: %v", err)
	}
	pnl := 500000.0
	vol := 1000.0
	tc := int64(3)
	lc, sc := int64(2), int64(1)
	m := &PeriodMetrics{
		VenueID: venueID, WalletAddress: addr, Period: Period30D,
		AsOf: time.Now().UTC(), PnL: &pnl, RealizedPnL: &pnl, Volume: &vol,
		TradeCount: &tc, LongCount: &lc, ShortCount: &sc,
		DataStatus: DataReady, CalculationVersion: CurrentCalculationVersion,
	}
	if err := repo.UpsertPeriodMetrics(ctx, m); err != nil {
		t.Fatalf("period metrics: %v", err)
	}
	day := time.Now().UTC().Truncate(24 * time.Hour)
	rpnl := 500000.0
	ds := &DailyStats{
		VenueID: venueID, WalletAddress: addr, StatDate: day,
		RealizedPnL: &rpnl, TradeCount: 1, LongCount: 1, ShortCount: 0,
	}
	if err := repo.UpsertDailyStats(ctx, ds); err != nil {
		t.Fatalf("daily stats: %v", err)
	}
	eq := 600000.0
	if err := repo.UpsertEquityDaily(ctx, venueID, addr, EquityDay{
		Date: day, StartEquity: &eq, EndEquity: &eq, PeakEquity: &eq,
	}); err != nil {
		t.Fatalf("equity daily: %v", err)
	}
	t.Cleanup(func() {
		c := context.Background()
		_, _ = pool.Exec(c, `DELETE FROM trader_daily_stats WHERE venue_id=$1 AND wallet_address=$2`, venueID, addr)
		_, _ = pool.Exec(c, `DELETE FROM trader_equity_daily WHERE venue_id=$1 AND wallet_address=$2`, venueID, addr)
		_, _ = pool.Exec(c, `DELETE FROM trader_period_metrics WHERE venue_id=$1 AND wallet_address=$2`, venueID, addr)
		_, _ = pool.Exec(c, `DELETE FROM trader_daily_stats WHERE venue_id=$1`, venueID)
		_, _ = pool.Exec(c, `DELETE FROM trader_equity_daily WHERE venue_id=$1`, venueID)
		_, _ = pool.Exec(c, `DELETE FROM trader_period_metrics WHERE venue_id=$1`, venueID)
	})
	return addr
}

func TestRepo_OverviewSeriesSnapshot_RoundTrip(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	venueID, _ := newSeriesVenue(t, pool, "snap-roundtrip")

	absent, err := repo.GetOverviewSeriesSnapshot(ctx, venueID)
	if err != nil || absent != nil {
		t.Fatalf("absent snapshot: snap=%+v err=%v", absent, err)
	}

	computedAt := time.Now().UTC().Truncate(time.Microsecond)
	payload1 := []byte(`{"venue":"v1","period":"30D","pnl_metric":"realized_pnl","series_days":30,"series_wallets":2,"pnl_series":[],"account_series":[]}`)
	if err := repo.UpsertOverviewSeriesSnapshot(ctx, venueID, payload1, computedAt); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	got, err := repo.GetOverviewSeriesSnapshot(ctx, venueID)
	if err != nil || got == nil {
		t.Fatalf("get after upsert: snap=%+v err=%v", got, err)
	}
	if got.VenueID != venueID || !got.ComputedAt.Equal(computedAt) {
		t.Fatalf("snapshot row mismatch: %+v", *got)
	}
	var obj map[string]any
	if err := json.Unmarshal(got.Payload, &obj); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if obj["venue"] != "v1" || obj["series_wallets"].(float64) != 2 {
		t.Fatalf("unexpected payload: %s", got.Payload)
	}

	computedAt2 := computedAt.Add(time.Minute)
	payload2 := []byte(`{"venue":"v2","period":"30D","pnl_metric":"realized_pnl","series_days":30,"series_wallets":5,"pnl_series":[],"account_series":[]}`)
	if err := repo.UpsertOverviewSeriesSnapshot(ctx, venueID, payload2, computedAt2); err != nil {
		t.Fatalf("overwrite: %v", err)
	}
	got2, err := repo.GetOverviewSeriesSnapshot(ctx, venueID)
	if err != nil || got2 == nil {
		t.Fatalf("get after overwrite: snap=%+v err=%v", got2, err)
	}
	if !got2.ComputedAt.Equal(computedAt2) {
		t.Fatalf("overwritten computed_at=%v want %v", got2.ComputedAt, computedAt2)
	}
	obj = map[string]any{}
	if err := json.Unmarshal(got2.Payload, &obj); err != nil {
		t.Fatalf("decode overwritten payload: %v", err)
	}
	if obj["venue"] != "v2" || obj["series_wallets"].(float64) != 5 {
		t.Fatalf("unexpected overwritten payload: %s", got2.Payload)
	}
}

func TestOverviewSeries_SnapshotFreshHitAndFallback(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	venueID, code := newSeriesVenue(t, pool, "fresh-snap")
	seedSeriesData(t, pool, repo, venueID)

	svc := NewService(repo, nil, nil)
	first, err := svc.OverviewSeries(ctx, code)
	if err != nil {
		t.Fatalf("live compute: %v", err)
	}
	if first.SeriesWallets != 1 || len(first.PnlSeries) == 0 || len(first.AccountSeries) == 0 {
		t.Fatalf("unexpected live series: %+v", *first)
	}

	// Remove live source rows: a fresh DB snapshot must avoid live compute.
	if _, err := pool.Exec(ctx, `DELETE FROM trader_daily_stats WHERE venue_id=$1`, venueID); err != nil {
		t.Fatalf("delete daily stats: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM trader_equity_daily WHERE venue_id=$1`, venueID); err != nil {
		t.Fatalf("delete equity: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM trader_period_metrics WHERE venue_id=$1`, venueID); err != nil {
		t.Fatalf("delete period metrics: %v", err)
	}

	svc2 := NewService(repo, nil, nil)
	second, err := svc2.OverviewSeries(ctx, code)
	if err != nil {
		t.Fatalf("snapshot hit: %v", err)
	}
	if second.SeriesWallets != 1 || len(second.PnlSeries) != len(first.PnlSeries) || len(second.AccountSeries) != len(first.AccountSeries) {
		t.Fatalf("snapshot hit shape mismatch: %+v", *second)
	}

	// Snapshot decode hit populated memory: removing the DB row still serves.
	if _, err := pool.Exec(ctx, `DELETE FROM trader_overview_series_snapshots WHERE venue_id=$1`, venueID); err != nil {
		t.Fatalf("delete snapshot: %v", err)
	}
	third, err := svc2.OverviewSeries(ctx, code)
	if err != nil {
		t.Fatalf("memory hit after snapshot delete: %v", err)
	}
	if third.SeriesWallets != 1 || len(third.PnlSeries) == 0 {
		t.Fatalf("memory hit lost snapshot value: %+v", *third)
	}

	// Corrupt fresh snapshot is ignored and live compute rewrites it.
	corrupt := []byte(`{"pnl_series":"not-an-array"}`)
	if err := repo.UpsertOverviewSeriesSnapshot(ctx, venueID, corrupt, time.Now().UTC()); err != nil {
		t.Fatalf("upsert corrupt snapshot: %v", err)
	}
	svc3 := NewService(repo, nil, nil)
	fourth, err := svc3.OverviewSeries(ctx, code)
	if err != nil {
		t.Fatalf("corrupt snapshot fallback: %v", err)
	}
	if fourth.SeriesWallets != 0 || fourth.PnlSeries == nil || fourth.AccountSeries == nil || len(fourth.PnlSeries) != 0 {
		t.Fatalf("expected empty live series after fallback, got %+v", *fourth)
	}
	snap, err := repo.GetOverviewSeriesSnapshot(ctx, venueID)
	if err != nil || snap == nil {
		t.Fatalf("snapshot after fallback: snap=%+v err=%v", snap, err)
	}
	var decoded OverviewSeries
	if err := json.Unmarshal(snap.Payload, &decoded); err != nil {
		t.Fatalf("fallback did not rewrite decodable snapshot: %v", err)
	}

	// Missing snapshot falls back to live compute too.
	if _, err := pool.Exec(ctx, `DELETE FROM trader_overview_series_snapshots WHERE venue_id=$1`, venueID); err != nil {
		t.Fatalf("delete snapshot 2: %v", err)
	}
	svc4 := NewService(repo, nil, nil)
	fifth, err := svc4.OverviewSeries(ctx, code)
	if err != nil || fifth.SeriesWallets != 0 {
		t.Fatalf("missing snapshot fallback: res=%+v err=%v", fifth, err)
	}
}

func TestOverviewSeries_SnapshotHitReturnsIndependentClone(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	venueID, code := newSeriesVenue(t, pool, "snap-clone")
	seedSeriesData(t, pool, repo, venueID)

	live, err := NewService(repo, nil, nil).OverviewSeries(ctx, code)
	if err != nil {
		t.Fatalf("live compute: %v", err)
	}
	wantPnl := append([]DailyPnLSeriesRow(nil), live.PnlSeries...)
	wantAcct := append([]DailyPnLSeriesRow(nil), live.AccountSeries...)
	if len(wantPnl) == 0 || len(wantAcct) == 0 {
		t.Fatalf("seed did not produce series rows: pnl=%d account=%d", len(wantPnl), len(wantAcct))
	}

	// Fresh service with empty memory: this call hits the fresh DB snapshot.
	svc := NewService(repo, nil, nil)
	hit, err := svc.OverviewSeries(ctx, code)
	if err != nil {
		t.Fatalf("snapshot hit: %v", err)
	}
	if !reflect.DeepEqual(hit.PnlSeries, wantPnl) || !reflect.DeepEqual(hit.AccountSeries, wantAcct) {
		t.Fatalf("snapshot hit mismatch: pnl=%+v account=%+v", hit.PnlSeries, hit.AccountSeries)
	}

	hit.PnlSeries[0].Bucket = "corrupted"
	hit.PnlSeries[0].Pnl = -12345
	hit.AccountSeries[0].Bucket = "corrupted"
	hit.AccountSeries[0].Pnl = -67890
	hit.PnlSeries = append(hit.PnlSeries, DailyPnLSeriesRow{Bucket: "extra"})

	// Remove both snapshot and source rows: the next call must come from the
	// memory entry populated by the snapshot hit, and must be unchanged.
	if _, err := pool.Exec(ctx, `DELETE FROM trader_overview_series_snapshots WHERE venue_id=$1`, venueID); err != nil {
		t.Fatalf("delete snapshot: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM trader_daily_stats WHERE venue_id=$1`, venueID); err != nil {
		t.Fatalf("delete daily stats: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM trader_equity_daily WHERE venue_id=$1`, venueID); err != nil {
		t.Fatalf("delete equity: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM trader_period_metrics WHERE venue_id=$1`, venueID); err != nil {
		t.Fatalf("delete period metrics: %v", err)
	}

	again, err := svc.OverviewSeries(ctx, code)
	if err != nil {
		t.Fatalf("memory hit after snapshot-hit mutation: %v", err)
	}
	if !reflect.DeepEqual(again.PnlSeries, wantPnl) || !reflect.DeepEqual(again.AccountSeries, wantAcct) {
		t.Fatalf("snapshot-hit cache corrupted through returned slices: pnl=%+v account=%+v", again.PnlSeries, again.AccountSeries)
	}
	if &hit.PnlSeries[0] == &again.PnlSeries[0] || &hit.AccountSeries[0] == &again.AccountSeries[0] {
		t.Fatal("snapshot-hit response aliases cached slice backing storage")
	}

	// Memory-hit responses are independently cloned too.
	again.PnlSeries[0].Pnl = -999
	again.AccountSeries[0].Pnl = -777
	third, err := svc.OverviewSeries(ctx, code)
	if err != nil {
		t.Fatalf("second memory hit: %v", err)
	}
	if !reflect.DeepEqual(third.PnlSeries, wantPnl) || !reflect.DeepEqual(third.AccountSeries, wantAcct) {
		t.Fatalf("memory-hit cache corrupted through returned slices: pnl=%+v account=%+v", third.PnlSeries, third.AccountSeries)
	}
	if &again.PnlSeries[0] == &third.PnlSeries[0] || &again.AccountSeries[0] == &third.AccountSeries[0] {
		t.Fatal("memory-hit response aliases cached slice backing storage")
	}
}

func TestOverviewSeries_StaleSnapshotFallsBackToLive(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	venueID, code := newSeriesVenue(t, pool, "stale-snap")
	seedSeriesData(t, pool, repo, venueID)

	staleAt := time.Now().UTC().Add(-time.Hour)
	empty, err := json.Marshal(OverviewSeries{
		Venue: code, Period: overviewPeriod, PnlMetric: overviewPnlMetric, SeriesDays: overviewSeriesDays,
		PnlSeries: []DailyPnLSeriesRow{}, AccountSeries: []DailyPnLSeriesRow{},
	})
	if err != nil {
		t.Fatalf("marshal empty snapshot: %v", err)
	}
	if err := repo.UpsertOverviewSeriesSnapshot(ctx, venueID, empty, staleAt); err != nil {
		t.Fatalf("upsert stale snapshot: %v", err)
	}

	svc := NewService(repo, nil, nil)
	got, err := svc.OverviewSeries(ctx, code)
	if err != nil {
		t.Fatalf("stale snapshot fallback: %v", err)
	}
	if got.SeriesWallets != 1 || len(got.PnlSeries) == 0 {
		t.Fatalf("stale snapshot was used instead of live compute: %+v", *got)
	}
	snap, err := repo.GetOverviewSeriesSnapshot(ctx, venueID)
	if err != nil || snap == nil {
		t.Fatalf("fresh snapshot after fallback: snap=%+v err=%v", snap, err)
	}
	if !snap.ComputedAt.After(staleAt) {
		t.Fatalf("snapshot computed_at not refreshed: %v", snap.ComputedAt)
	}
}

func TestOverviewSeries_ExpiredServesStaleAndRefreshesOnce(t *testing.T) {
	ctx := context.Background()
	rec := &queryRecorder{}
	pool := testPoolWithRecorder(t, rec)
	repo := NewRepository(pool)
	venueID, code := newSeriesVenue(t, pool, "swr")
	seedSeriesData(t, pool, repo, venueID)

	svc := NewService(repo, nil, nil)
	first, err := svc.OverviewSeries(ctx, code)
	if err != nil {
		t.Fatalf("first OverviewSeries: %v", err)
	}
	if first.SeriesWallets != 1 {
		t.Fatalf("unexpected first SeriesWallets: %d", first.SeriesWallets)
	}

	svc.overviewSeriesMu.Lock()
	c, ok := svc.overviewSeriesCache[code]
	if !ok {
		svc.overviewSeriesMu.Unlock()
		t.Fatal("memory cache not populated")
	}
	c.exp = time.Now().Add(-time.Minute)
	c.refreshing = false
	svc.overviewSeriesCache[code] = c
	svc.overviewSeriesMu.Unlock()

	rec.reset()

	const callers = 5
	var wg sync.WaitGroup
	results := make(chan *OverviewSeries, callers)
	errs := make(chan error, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := svc.OverviewSeries(context.Background(), code)
			if err != nil {
				errs <- err
				return
			}
			results <- res
		}()
	}
	wg.Wait()
	close(errs)
	close(results)
	for err := range errs {
		t.Fatalf("stale caller error: %v", err)
	}
	for res := range results {
		if res.SeriesWallets != first.SeriesWallets || len(res.PnlSeries) != len(first.PnlSeries) {
			t.Fatalf("stale response mismatch: %+v", *res)
		}
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		svc.overviewSeriesMu.Lock()
		cur := svc.overviewSeriesCache[code]
		svc.overviewSeriesMu.Unlock()
		if !cur.refreshing && cur.exp.After(time.Now()) &&
			rec.count("SELECT COUNT(DISTINCT d.wallet_address)::int") >= 1 &&
			rec.count("INSERT INTO trader_overview_series_snapshots") >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("async refresh did not complete")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := rec.count("SELECT COUNT(DISTINCT d.wallet_address)::int"); got != 1 {
		t.Fatalf("series live compute count=%d want 1", got)
	}
	if got := rec.count("INSERT INTO trader_overview_series_snapshots"); got != 1 {
		t.Fatalf("series snapshot upsert count=%d want 1", got)
	}
}

func TestOverviewSeries_SnapshotUpsertFailureDoesNotFailResponse(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rec := &queryRecorder{onQuery: func(sql string) {
		if strings.Contains(sql, "INSERT INTO trader_overview_series_snapshots") {
			cancel()
		}
	}}
	pool := testPoolWithRecorder(t, rec)
	repo := NewRepository(pool)
	venueID, code := newSeriesVenue(t, pool, "upsert-fail")
	seedSeriesData(t, pool, repo, venueID)

	svc := NewService(repo, nil, nil)
	got, err := svc.OverviewSeries(ctx, code)
	if err != nil {
		t.Fatalf("snapshot upsert failure leaked to response: %v", err)
	}
	if got == nil || got.SeriesWallets != 1 || len(got.PnlSeries) == 0 {
		t.Fatalf("unexpected response: %+v", got)
	}
	snap, err := repo.GetOverviewSeriesSnapshot(context.Background(), venueID)
	if err != nil {
		t.Fatalf("get snapshot: %v", err)
	}
	if snap != nil {
		t.Fatalf("expected canceled upsert to leave snapshot absent, got %+v", *snap)
	}
}

func TestOverviewSeries_LiveComputeErrorPreservedAndUnknownVenue(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rec := &queryRecorder{onQuery: func(sql string) {
		if strings.Contains(sql, "SELECT COUNT(DISTINCT d.wallet_address)::int") {
			cancel()
		}
	}}
	pool := testPoolWithRecorder(t, rec)
	repo := NewRepository(pool)
	venueID, code := newSeriesVenue(t, pool, "compute-fail")
	seedSeriesData(t, pool, repo, venueID)

	svc := NewService(repo, nil, nil)
	if got, err := svc.OverviewSeries(ctx, code); err == nil || got != nil {
		t.Fatalf("expected live compute error with no stale entry, got res=%+v err=%v", got, err)
	}

	var appErr *domain.AppError
	if _, err := svc.OverviewSeries(context.Background(), "unknown-venue-"+uuid.NewString()); !errors.As(err, &appErr) || appErr.Code != domain.ErrCodeInvalidFilter {
		t.Fatalf("unknown venue error=%v want INVALID_FILTER", err)
	}
}

func TestService_RefreshOverviewSnapshots_WarmsOverviewAndSeries(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	venueID, code := newSeriesVenue(t, pool, "refresh")
	seedSeriesData(t, pool, repo, venueID)
	if _, err := pool.Exec(ctx, `DELETE FROM trader_overview_snapshots WHERE venue_id=$1`, venueID); err != nil {
		t.Fatalf("clean overview snapshot: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM trader_overview_series_snapshots WHERE venue_id=$1`, venueID); err != nil {
		t.Fatalf("clean series snapshot: %v", err)
	}

	svc := NewService(repo, nil, nil)
	svc.RefreshOverviewSnapshots(ctx, venueID)

	ovSnap, err := repo.GetOverviewSnapshot(ctx, venueID)
	if err != nil || ovSnap == nil {
		t.Fatalf("overview snapshot not refreshed: snap=%+v err=%v", ovSnap, err)
	}
	serSnap, err := repo.GetOverviewSeriesSnapshot(ctx, venueID)
	if err != nil || serSnap == nil {
		t.Fatalf("series snapshot not refreshed: snap=%+v err=%v", serSnap, err)
	}
	var series OverviewSeries
	if err := json.Unmarshal(serSnap.Payload, &series); err != nil {
		t.Fatalf("decode series snapshot: %v", err)
	}
	if series.SeriesWallets != 1 || len(series.PnlSeries) == 0 || series.Venue != code {
		t.Fatalf("unexpected series snapshot: %+v", series)
	}

	svc.overviewMu.Lock()
	_, ovCached := svc.overviewCache[code]
	svc.overviewMu.Unlock()
	if !ovCached {
		t.Errorf("overview memory cache not populated for %s", code)
	}
	svc.overviewSeriesMu.Lock()
	_, serCached := svc.overviewSeriesCache[code]
	svc.overviewSeriesMu.Unlock()
	if !serCached {
		t.Errorf("series memory cache not populated for %s", code)
	}
}

func TestService_WarmOverviewCache_WarmsBoth(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, `
		INSERT INTO venues (code, name, venue_type)
		VALUES ('hyperliquid', 'Hyperliquid', 'PERP_DEX')
		ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("ensure default venue: %v", err)
	}
	repo := NewRepository(pool)
	venueID, err := repo.VenueIDByCode(ctx, DefaultVenue)
	if err != nil {
		t.Fatalf("default venue id: %v", err)
	}

	svc := NewService(repo, nil, nil)
	svc.WarmOverviewCache(ctx)

	ovSnap, err := repo.GetOverviewSnapshot(ctx, venueID)
	if err != nil || ovSnap == nil {
		t.Fatalf("warm overview snapshot missing: snap=%+v err=%v", ovSnap, err)
	}
	serSnap, err := repo.GetOverviewSeriesSnapshot(ctx, venueID)
	if err != nil || serSnap == nil {
		t.Fatalf("warm series snapshot missing: snap=%+v err=%v", serSnap, err)
	}
	svc.overviewMu.Lock()
	_, ovCached := svc.overviewCache[DefaultVenue]
	svc.overviewMu.Unlock()
	if !ovCached {
		t.Error("warm overview memory cache missing")
	}
	svc.overviewSeriesMu.Lock()
	_, serCached := svc.overviewSeriesCache[DefaultVenue]
	svc.overviewSeriesMu.Unlock()
	if !serCached {
		t.Error("warm series memory cache missing")
	}
}

func setupP1MigrateTestDB(t *testing.T) string {
	t.Helper()
	host := os.Getenv("ARBITRAGE_DB_HOST")
	if host == "" {
		host = "localhost"
	}
	port := os.Getenv("ARBITRAGE_DB_PORT")
	if port == "" {
		port = "5433"
	}
	const dbName = "arbitrage_p1_series_migrate_test"
	adminDSN := fmt.Sprintf("postgres://test:test@%s:%s/postgres?sslmode=disable", host, port)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	admin, err := pgxpool.New(ctx, adminDSN)
	if err != nil {
		t.Fatalf("connect maintenance db: %v", err)
	}
	if err := admin.Ping(ctx); err != nil {
		admin.Close()
		t.Fatalf("ping maintenance db: %v", err)
	}
	if _, err := admin.Exec(ctx, fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", dbName)); err != nil {
		admin.Close()
		t.Fatalf("drop test db: %v", err)
	}
	if _, err := admin.Exec(ctx, fmt.Sprintf("CREATE DATABASE %s", dbName)); err != nil {
		admin.Close()
		t.Fatalf("create test db: %v", err)
	}
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer ccancel()
		_, _ = admin.Exec(cctx, fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", dbName))
		admin.Close()
	})
	return fmt.Sprintf("postgres://test:test@%s:%s/%s?sslmode=disable", host, port, dbName)
}

func TestMigrate_000069_OverviewSeriesSnapshotsUpDownUp(t *testing.T) {
	url := setupP1MigrateTestDB(t)
	if _, err := database.RunMigrate(url, []string{"up"}); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatalf("connect migrated db: %v", err)
	}
	defer pool.Close()
	tableExists := func() bool {
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT to_regclass('trader_overview_series_snapshots') IS NOT NULL`).Scan(&exists); err != nil {
			t.Fatalf("check table: %v", err)
		}
		return exists
	}
	if !tableExists() {
		t.Fatal("table missing after up")
	}
	if _, err := database.RunMigrate(url, []string{"down", "1"}); err != nil {
		t.Fatalf("migrate down 1: %v", err)
	}
	if tableExists() {
		t.Fatal("table still present after down")
	}
	if _, err := database.RunMigrate(url, []string{"up"}); err != nil {
		t.Fatalf("migrate re-up: %v", err)
	}
	if !tableExists() {
		t.Fatal("table missing after re-up")
	}
}
