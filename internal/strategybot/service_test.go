package strategybot

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/abi"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/broker"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/compile"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/data"
)

type fakeStore struct {
	strategies      map[uuid.UUID]*StrategyBot
	artifactsBySHA  map[string]*StrategyArtifact
	artifactsByID   map[uuid.UUID]*StrategyArtifact
	runs            map[uuid.UUID]*BacktestRun
	trades          map[uuid.UUID][]BacktestTrade
	equity          map[uuid.UUID][]BacktestEquityPoint
	takerBps        map[uuid.UUID]int
	liquidity       map[broker.InstrumentKey]float64
	candles         map[fakeSeriesKey][]abi.Candle
	books           map[fakeSeriesKey][]*data.BookSnapshotRecord
	tapes           map[fakeSeriesKey][]data.TapeTrade
	funding         []data.FundingSnapshot
	artifactCreates int
	runCreates      int
}

type fakeSeriesKey struct {
	venueID   uuid.UUID
	symbol    string
	timeframe string
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		strategies:     map[uuid.UUID]*StrategyBot{},
		artifactsBySHA: map[string]*StrategyArtifact{},
		artifactsByID:  map[uuid.UUID]*StrategyArtifact{},
		runs:           map[uuid.UUID]*BacktestRun{},
		trades:         map[uuid.UUID][]BacktestTrade{},
		equity:         map[uuid.UUID][]BacktestEquityPoint{},
		takerBps:       map[uuid.UUID]int{},
		liquidity:      map[broker.InstrumentKey]float64{},
		candles:        map[fakeSeriesKey][]abi.Candle{},
		books:          map[fakeSeriesKey][]*data.BookSnapshotRecord{},
		tapes:          map[fakeSeriesKey][]data.TapeTrade{},
	}
}

func cloneStrategy(s *StrategyBot) *StrategyBot {
	if s == nil {
		return nil
	}
	cp := *s
	cp.Params = cloneParams(s.Params)
	if s.ArtifactID != nil {
		id := *s.ArtifactID
		cp.ArtifactID = &id
	}
	return &cp
}

func (f *fakeStore) CreateStrategy(_ context.Context, s *StrategyBot) error {
	f.strategies[s.ID] = cloneStrategy(s)
	return nil
}

func (f *fakeStore) GetStrategy(_ context.Context, ownerID, id uuid.UUID) (*StrategyBot, error) {
	s, ok := f.strategies[id]
	if !ok || s.CreatedBy != ownerID {
		return nil, domain.NewError(domain.ErrCodeNotFound, "strategy not found")
	}
	return cloneStrategy(s), nil
}

func (f *fakeStore) ListStrategies(_ context.Context, ownerID uuid.UUID, limit, offset int) ([]*StrategyBot, int, error) {
	all := make([]*StrategyBot, 0)
	for _, s := range f.strategies {
		if s.CreatedBy == ownerID {
			all = append(all, cloneStrategy(s))
		}
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].CreatedAt.Equal(all[j].CreatedAt) {
			return all[i].ID.String() < all[j].ID.String()
		}
		return all[i].CreatedAt.After(all[j].CreatedAt)
	})
	total := len(all)
	if offset >= total {
		return []*StrategyBot{}, total, nil
	}
	end := offset + limit
	if end > total {
		end = total
	}
	return all[offset:end], total, nil
}

func (f *fakeStore) UpdateStrategy(_ context.Context, s *StrategyBot) error {
	existing, ok := f.strategies[s.ID]
	if !ok || existing.CreatedBy != s.CreatedBy {
		return domain.NewError(domain.ErrCodeNotFound, "strategy not found")
	}
	f.strategies[s.ID] = cloneStrategy(s)
	return nil
}

func (f *fakeStore) DeleteStrategy(_ context.Context, ownerID, id uuid.UUID) error {
	s, ok := f.strategies[id]
	if !ok || s.CreatedBy != ownerID {
		return domain.NewError(domain.ErrCodeNotFound, "strategy not found")
	}
	delete(f.strategies, id)
	return nil
}

func (f *fakeStore) GetArtifactBySHA(_ context.Context, sha string) (*StrategyArtifact, error) {
	a, ok := f.artifactsBySHA[sha]
	if !ok {
		return nil, nil
	}
	cp := *a
	return &cp, nil
}

func (f *fakeStore) GetArtifactByID(_ context.Context, id uuid.UUID) (*StrategyArtifact, error) {
	a, ok := f.artifactsByID[id]
	if !ok {
		return nil, domain.NewError(domain.ErrCodeBotArtifactMissing, "compiled artifact not found")
	}
	cp := *a
	cp.Wasm = append([]byte(nil), a.Wasm...)
	return &cp, nil
}

func (f *fakeStore) CreateArtifact(_ context.Context, a *StrategyArtifact) error {
	if _, exists := f.artifactsBySHA[a.SHA256]; exists {
		return errors.New("duplicate sha256")
	}
	cp := *a
	cp.Wasm = append([]byte(nil), a.Wasm...)
	f.artifactsBySHA[a.SHA256] = &cp
	f.artifactsByID[a.ID] = &cp
	f.artifactCreates++
	return nil
}

func (f *fakeStore) SetStrategyArtifact(_ context.Context, ownerID, strategyID, artifactID uuid.UUID) error {
	s, ok := f.strategies[strategyID]
	if !ok || s.CreatedBy != ownerID {
		return domain.NewError(domain.ErrCodeNotFound, "strategy not found")
	}
	id := artifactID
	s.ArtifactID = &id
	s.Status = StatusCompiled
	return nil
}

func (f *fakeStore) CreateBacktestRun(_ context.Context, run *BacktestRun) error {
	cp := *run
	f.runs[run.ID] = &cp
	f.runCreates++
	return nil
}

func (f *fakeStore) CompleteBacktestRun(_ context.Context, runID uuid.UUID, metrics []byte, finishedAt time.Time, trades []BacktestTrade, equity []BacktestEquityPoint) error {
	run, ok := f.runs[runID]
	if !ok {
		return domain.NewError(domain.ErrCodeNotFound, "backtest run not found")
	}
	run.Status = RunStatusCompleted
	run.Metrics = json.RawMessage(append([]byte(nil), metrics...))
	t := finishedAt.UTC()
	run.FinishedAt = &t
	f.trades[runID] = append([]BacktestTrade(nil), trades...)
	f.equity[runID] = append([]BacktestEquityPoint(nil), equity...)
	return nil
}

func (f *fakeStore) FailBacktestRun(_ context.Context, runID uuid.UUID, finishedAt time.Time) error {
	run, ok := f.runs[runID]
	if !ok {
		return domain.NewError(domain.ErrCodeNotFound, "backtest run not found")
	}
	run.Status = RunStatusFailed
	t := finishedAt.UTC()
	run.FinishedAt = &t
	return nil
}

func (f *fakeStore) ownsRun(ownerID uuid.UUID, run *BacktestRun) bool {
	if run == nil {
		return false
	}
	s, ok := f.strategies[run.StrategyID]
	return ok && s.CreatedBy == ownerID
}

func (f *fakeStore) GetBacktestRun(_ context.Context, ownerID, runID uuid.UUID) (*BacktestRun, error) {
	run, ok := f.runs[runID]
	if !ok || !f.ownsRun(ownerID, run) {
		return nil, domain.NewError(domain.ErrCodeNotFound, "backtest not found")
	}
	cp := *run
	return &cp, nil
}

func (f *fakeStore) ListBacktestTrades(_ context.Context, ownerID, runID uuid.UUID) ([]BacktestTrade, error) {
	if !f.ownsRun(ownerID, f.runs[runID]) {
		return nil, domain.NewError(domain.ErrCodeNotFound, "backtest not found")
	}
	return append([]BacktestTrade(nil), f.trades[runID]...), nil
}

func (f *fakeStore) ListBacktestEquity(_ context.Context, ownerID, runID uuid.UUID) ([]BacktestEquityPoint, error) {
	if !f.ownsRun(ownerID, f.runs[runID]) {
		return nil, domain.NewError(domain.ErrCodeNotFound, "backtest not found")
	}
	return append([]BacktestEquityPoint(nil), f.equity[runID]...), nil
}

func (f *fakeStore) VenueTakerBps(_ context.Context, venueID uuid.UUID) (int, bool, error) {
	bps, ok := f.takerBps[venueID]
	return bps, ok, nil
}

func (f *fakeStore) InstrumentLiquidity(_ context.Context, venueID, instrumentID uuid.UUID) (float64, bool, error) {
	v, ok := f.liquidity[broker.InstrumentKey{VenueID: venueID, InstrumentID: instrumentID}]
	return v, ok, nil
}

func (f *fakeStore) ListOHLCVRange(_ context.Context, venueID uuid.UUID, symbol, timeframe string, from, to time.Time, limit int) ([]abi.Candle, error) {
	src := f.candles[fakeSeriesKey{venueID: venueID, symbol: symbol, timeframe: timeframe}]
	out := []abi.Candle{}
	fromMs, toMs := from.UTC().UnixMilli(), to.UTC().UnixMilli()
	for _, c := range src {
		if c.TS < fromMs || c.TS > toMs {
			continue
		}
		out = append(out, c)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (f *fakeStore) ListOHLCVTimeframes(_ context.Context, venueID uuid.UUID, symbol string) ([]string, error) {
	seen := map[string]bool{}
	for key := range f.candles {
		if key.venueID == venueID && key.symbol == symbol {
			seen[key.timeframe] = true
		}
	}
	out := make([]string, 0, len(seen))
	for tf := range seen {
		out = append(out, tf)
	}
	sort.Strings(out)
	return out, nil
}

func (f *fakeStore) ListBookSnapshotsRange(_ context.Context, venueID uuid.UUID, symbol string, from, to time.Time, limit int) ([]*data.BookSnapshotRecord, error) {
	out := []*data.BookSnapshotRecord{}
	fromMs, toMs := from.UTC().UnixMilli(), to.UTC().UnixMilli()
	for _, b := range f.books[fakeSeriesKey{venueID: venueID, symbol: symbol}] {
		ts := b.TS.UnixMilli()
		if ts < fromMs || ts > toMs {
			continue
		}
		out = append(out, b)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (f *fakeStore) ListTapeRange(_ context.Context, venueID uuid.UUID, symbol string, from, to time.Time, limit int) ([]data.TapeTrade, error) {
	out := []data.TapeTrade{}
	fromMs, toMs := from.UTC().UnixMilli(), to.UTC().UnixMilli()
	for _, tr := range f.tapes[fakeSeriesKey{venueID: venueID, symbol: symbol}] {
		ts := tr.TS.UnixMilli()
		if ts < fromMs || ts > toMs {
			continue
		}
		out = append(out, tr)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (f *fakeStore) LatestFundingAt(_ context.Context, _, _ uuid.UUID, at time.Time) (*data.FundingSnapshot, error) {
	var latest *data.FundingSnapshot
	for i := range f.funding {
		snap := f.funding[i]
		if !snap.ObservedAt.After(at) && (latest == nil || snap.ObservedAt.After(latest.ObservedAt)) {
			cp := snap
			latest = &cp
		}
	}
	return latest, nil
}

type fakeCompiler struct {
	artifact compile.Artifact
	err      error
	calls    int
	lastSrc  string
}

func (c *fakeCompiler) Build(_ context.Context, source string) (compile.Artifact, error) {
	c.calls++
	c.lastSrc = source
	if c.err != nil {
		return compile.Artifact{}, c.err
	}
	return c.artifact, nil
}

func readFixtureFile(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("read testdata/%s: %v", name, err)
	}
	return b
}

type fixtureCandle struct {
	TS int64   `json:"ts"`
	O  float64 `json:"o"`
	H  float64 `json:"h"`
	L  float64 `json:"l"`
	C  float64 `json:"c"`
	V  float64 `json:"v"`
}

type fixtureData struct {
	Symbol    string          `json:"symbol"`
	Timeframe string          `json:"timeframe"`
	Candles   []fixtureCandle `json:"candles"`
}

func loadFixtureData(t *testing.T) (fixtureData, []abi.Candle) {
	t.Helper()
	var ds fixtureData
	if err := json.Unmarshal(readFixtureFile(t, "ohlcv_btcusdt_1h.json"), &ds); err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	out := make([]abi.Candle, len(ds.Candles))
	for i, b := range ds.Candles {
		out[i] = abi.Candle{Open: b.O, High: b.H, Low: b.L, Close: b.C, Volume: b.V, TS: b.TS}
	}
	return ds, out
}

func fixtureArtifact(t *testing.T, wasmName string) compile.Artifact {
	t.Helper()
	wasm := readFixtureFile(t, wasmName)
	return compile.Artifact{
		Wasm:            wasm,
		SHA256:          compile.SHA256Hex(wasm),
		CompilerVersion: compile.PinnedCompilerVersion,
		SchemaVersion:   1,
	}
}

func seedCompiledStrategy(t *testing.T) (*fakeStore, *StrategyBot, uuid.UUID, uuid.UUID, fixtureData) {
	t.Helper()
	store := newFakeStore()
	tenantID, userID := uuid.New(), uuid.New()
	venueID := uuid.New()
	ds, candles := loadFixtureData(t)
	now := time.Now().UTC()
	b := &StrategyBot{
		ID: uuid.New(), TenantID: tenantID, Name: "SMA", Symbol: ds.Symbol,
		Source: "export function on_init(): i32 { return 0; }", Params: map[string]float64{"qty": 0.1},
		Status: StatusDraft, Mode: ModePaper, CreatedBy: userID, CreatedAt: now, UpdatedAt: now,
	}
	store.strategies[b.ID] = cloneStrategy(b)
	store.candles[fakeSeriesKey{venueID: venueID, symbol: ds.Symbol, timeframe: ds.Timeframe}] = candles
	compiler := &fakeCompiler{artifact: fixtureArtifact(t, "sma_cross.wasm")}
	svc := NewService(store, compiler)
	if _, err := svc.CompileStrategy(context.Background(), b.CreatedBy, b.ID); err != nil {
		t.Fatalf("seed compile: %v", err)
	}
	return store, b, tenantID, venueID, ds
}

func baseBacktestReq(b *StrategyBot, venueID, instrumentID uuid.UUID, ds fixtureData) BacktestRequest {
	return BacktestRequest{
		StrategyID:    &b.ID,
		VenueID:       venueID,
		InstrumentID:  instrumentID,
		Symbol:        ds.Symbol,
		Timeframe:     ds.Timeframe,
		From:          time.UnixMilli(ds.Candles[0].TS).UTC(),
		To:            time.UnixMilli(ds.Candles[len(ds.Candles)-1].TS).UTC(),
		InitialEquity: 10000,
	}
}

func appCode(t *testing.T, err error) domain.ErrorCode {
	t.Helper()
	var ae *domain.AppError
	if !errors.As(err, &ae) {
		t.Fatalf("expected *domain.AppError, got %T: %v", err, err)
	}
	return ae.Code
}

func TestService_StrategyCRUD(t *testing.T) {
	store := newFakeStore()
	compiler := &fakeCompiler{artifact: fixtureArtifact(t, "sma_cross.wasm")}
	svc := NewService(store, compiler)
	ctx := context.Background()
	tenantID, userID := uuid.New(), uuid.New()

	if _, err := svc.CreateStrategy(ctx, userID, tenantID, CreateStrategyRequest{Name: " ", Symbol: "BTCUSDT", Source: "x"}); appCode(t, err) != domain.ErrCodeValidation {
		t.Fatalf("empty name should fail validation: %v", err)
	}
	if _, err := svc.CreateStrategy(ctx, userID, tenantID, CreateStrategyRequest{Name: "n", Symbol: "BTCUSDT", Source: "x", Params: map[string]float64{"q": math.NaN()}}); appCode(t, err) != domain.ErrCodeValidation {
		t.Fatalf("NaN param should fail validation: %v", err)
	}
	detail, err := svc.CreateStrategy(ctx, userID, tenantID, CreateStrategyRequest{
		Name: " SMA Cross ", Symbol: " BTCUSDT ", Source: " source ", Params: map[string]float64{"qty": 0.1},
	})
	if err != nil {
		t.Fatalf("CreateStrategy: %v", err)
	}
	if detail.Name != "SMA Cross" || detail.Symbol != "BTCUSDT" || detail.Status != StatusDraft || detail.Mode != ModePaper || detail.CreatedBy != userID {
		t.Fatalf("detail=%+v", detail)
	}
	if detail.Params["qty"] != 0.1 || detail.ArtifactID != nil {
		t.Fatalf("params/artifact mismatch: %+v", detail)
	}

	// Tenant isolation.
	if _, err := svc.GetStrategy(ctx, uuid.New(), detail.ID); appCode(t, err) != domain.ErrCodeNotFound {
		t.Fatalf("cross-tenant get should be not found: %v", err)
	}
	if _, total, err := svc.ListStrategies(ctx, userID, 1, 20); err != nil || total != 1 {
		t.Fatalf("ListStrategies total=%d err=%v", total, err)
	}
	if _, total, err := svc.ListStrategies(ctx, uuid.New(), 1, 20); err != nil || total != 0 {
		t.Fatalf("cross-tenant list total=%d err=%v", total, err)
	}

	// Compile, then editing source invalidates the artifact.
	meta, err := svc.CompileStrategy(ctx, userID, detail.ID)
	if err != nil {
		t.Fatalf("CompileStrategy: %v", err)
	}
	if meta.SHA256 == "" || meta.SchemaVersion != 1 || meta.CompilerVersion != compile.PinnedCompilerVersion {
		t.Fatalf("artifact meta=%+v", meta)
	}
	if _, err := svc.CompileStrategy(ctx, userID, detail.ID); err != nil {
		t.Fatalf("second compile: %v", err)
	}
	if store.artifactCreates != 1 {
		t.Fatalf("same sha should reuse artifact, creates=%d", store.artifactCreates)
	}
	detail, err = svc.GetStrategy(ctx, userID, detail.ID)
	if err != nil || detail.Status != StatusCompiled || detail.Artifact == nil || detail.ArtifactID == nil {
		t.Fatalf("compiled detail=%+v err=%v", detail, err)
	}
	if _, err := svc.UpdateStrategy(ctx, userID, detail.ID, UpdateStrategyRequest{}); appCode(t, err) != domain.ErrCodeValidation {
		t.Fatalf("empty update should fail validation: %v", err)
	}
	newName := "Renamed"
	updated, err := svc.UpdateStrategy(ctx, userID, detail.ID, UpdateStrategyRequest{Name: &newName})
	if err != nil || updated.Name != "Renamed" || updated.Status != StatusCompiled {
		t.Fatalf("name-only update should keep artifact: %+v err=%v", updated, err)
	}
	newSource := "export function on_init(): i32 { return 1; }"
	updated, err = svc.UpdateStrategy(ctx, userID, detail.ID, UpdateStrategyRequest{Source: &newSource})
	if err != nil || updated.Status != StatusDraft || updated.ArtifactID != nil || updated.Artifact != nil {
		t.Fatalf("source update should reset artifact: %+v err=%v", updated, err)
	}
	if err := svc.DeleteStrategy(ctx, uuid.New(), detail.ID); appCode(t, err) != domain.ErrCodeNotFound {
		t.Fatalf("cross-tenant delete: %v", err)
	}
	if err := svc.DeleteStrategy(ctx, userID, detail.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := svc.GetStrategy(ctx, userID, detail.ID); appCode(t, err) != domain.ErrCodeNotFound {
		t.Fatalf("deleted strategy should be gone: %v", err)
	}
}

func TestService_CompileStrategy_ErrorMapping(t *testing.T) {
	store := newFakeStore()
	tenantID, userID := uuid.New(), uuid.New()
	svc := NewService(store, &fakeCompiler{err: compile.ErrBackendUnavailable})
	detail, err := svc.CreateStrategy(context.Background(), userID, tenantID, CreateStrategyRequest{Name: "n", Symbol: "BTCUSDT", Source: "bad"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	_, err = svc.CompileStrategy(context.Background(), userID, detail.ID)
	if appCode(t, err) != domain.ErrCodeBotCompileBackendUnavailable {
		t.Fatalf("backend unavailable code: %v", err)
	}
	svc.compiler = &fakeCompiler{err: &compile.CompileError{ExitCode: 1, Output: "ERROR TS2304\n└─ in strategy.ts(3,10)"}}
	_, err = svc.CompileStrategy(context.Background(), userID, detail.ID)
	if appCode(t, err) != domain.ErrCodeBotCompileFailed {
		t.Fatalf("compile failed code: %v", err)
	}
	var ae *domain.AppError
	if !errors.As(err, &ae) || !strings.Contains(ae.Message, "strategy.ts(3,10)") {
		t.Fatalf("compile error should carry line info: %v", err)
	}
	svc.compiler = nil
	if _, err := svc.CompileStrategy(context.Background(), userID, detail.ID); appCode(t, err) != domain.ErrCodeBotCompileBackendUnavailable {
		t.Fatalf("nil compiler: %v", err)
	}
}

func TestService_RunBacktest_WithFixture(t *testing.T) {
	store, b, tenantID, venueID, ds := seedCompiledStrategy(t)
	instrumentID := uuid.New()
	store.takerBps[venueID] = 7
	store.liquidity[broker.InstrumentKey{VenueID: venueID, InstrumentID: instrumentID}] = 12
	svc := NewService(store, &fakeCompiler{})
	req := baseBacktestReq(b, venueID, instrumentID, ds)
	override := 3.0
	req.SlippageBps = &override
	res, err := svc.RunBacktest(context.Background(), b.CreatedBy, tenantID, b.ID, req)
	if err != nil {
		t.Fatalf("RunBacktest: %v", err)
	}
	if res.Status != RunStatusCompleted || len(res.Trades) != 8 || len(res.Equity) != 180 || res.Metrics.TradeCount != 8 {
		t.Fatalf("unexpected result: status=%s trades=%d equity=%d metrics=%+v", res.Status, len(res.Trades), len(res.Equity), res.Metrics)
	}
	wantPrice := ds.Candles[59].O * (1 - 3.0/1e4) * (1 - 7.0/1e4)
	if math.Abs(res.Trades[0].Price-wantPrice) > 1e-9 {
		t.Fatalf("first trade price=%v want %v (override 3bps > liquidity 12bps, fee 7bps)", res.Trades[0].Price, wantPrice)
	}
	if store.runCreates != 1 {
		t.Fatalf("runCreates=%d", store.runCreates)
	}
	stored := store.runs[res.RunID]
	if stored == nil || stored.Status != RunStatusCompleted || stored.FinishedAt == nil || stored.StartedAt == nil {
		t.Fatalf("stored run=%+v", stored)
	}
	if len(store.trades[res.RunID]) != 8 || len(store.equity[res.RunID]) != 180 {
		t.Fatalf("persisted collections: trades=%d equity=%d", len(store.trades[res.RunID]), len(store.equity[res.RunID]))
	}
	var storedMetrics BacktestMetrics
	if err := json.Unmarshal(stored.Metrics, &storedMetrics); err != nil {
		t.Fatalf("decode stored metrics: %v", err)
	}
	if storedMetrics != res.Metrics {
		t.Fatalf("stored metrics=%+v result=%+v", storedMetrics, res.Metrics)
	}

	got, err := svc.GetBacktest(context.Background(), b.CreatedBy, res.RunID)
	if err != nil {
		t.Fatalf("GetBacktest: %v", err)
	}
	if got.RunID != res.RunID || got.Status != RunStatusCompleted || got.Metrics != res.Metrics {
		t.Fatalf("GetBacktest mismatch: %+v", got)
	}
	if len(got.Trades) != 8 || len(got.Equity) != 180 {
		t.Fatalf("GetBacktest collections: trades=%d equity=%d", len(got.Trades), len(got.Equity))
	}
	if _, err := svc.GetBacktest(context.Background(), uuid.New(), res.RunID); appCode(t, err) != domain.ErrCodeNotFound {
		t.Fatalf("cross-tenant GetBacktest: %v", err)
	}
}

func TestService_RunBacktest_DefaultsFeeAndLiquidity(t *testing.T) {
	store, b, tenantID, venueID, ds := seedCompiledStrategy(t)
	instrumentID := uuid.New()
	store.liquidity[broker.InstrumentKey{VenueID: venueID, InstrumentID: instrumentID}] = 12
	svc := NewService(store, &fakeCompiler{})
	req := baseBacktestReq(b, venueID, instrumentID, ds)
	res, err := svc.RunBacktest(context.Background(), b.CreatedBy, tenantID, b.ID, req)
	if err != nil {
		t.Fatalf("RunBacktest: %v", err)
	}
	wantPrice := ds.Candles[59].O * (1 - 12.0/1e4) * (1 - 5.0/1e4)
	if math.Abs(res.Trades[0].Price-wantPrice) > 1e-9 {
		t.Fatalf("default fee(5bps)+liquidity(12bps) price=%v want %v", res.Trades[0].Price, wantPrice)
	}
}

func TestService_RunBacktest_ValidationAndNoRunOnValidation(t *testing.T) {
	store, b, tenantID, venueID, ds := seedCompiledStrategy(t)
	instrumentID := uuid.New()
	svc := NewService(store, &fakeCompiler{})
	ctx := context.Background()

	bad := []func(r *BacktestRequest){
		func(r *BacktestRequest) { r.VenueID = uuid.Nil },
		func(r *BacktestRequest) { r.InstrumentID = uuid.Nil },
		func(r *BacktestRequest) { r.Symbol = " " },
		func(r *BacktestRequest) { r.Timeframe = "1x" },
		func(r *BacktestRequest) { r.From = time.Time{} },
		func(r *BacktestRequest) { r.To = r.From },
		func(r *BacktestRequest) { r.InitialEquity = 0 },
		func(r *BacktestRequest) { r.FeeModel = "maker" },
		func(r *BacktestRequest) { r.SlippageModel = SlippageModelImpact },
		func(r *BacktestRequest) { v := -1.0; r.SlippageBps = &v },
		func(r *BacktestRequest) { other := uuid.New(); r.StrategyID = &other },
	}
	for i, mutate := range bad {
		req := baseBacktestReq(b, venueID, instrumentID, ds)
		mutate(&req)
		_, err := svc.RunBacktest(ctx, b.CreatedBy, tenantID, b.ID, req)
		if appCode(t, err) != domain.ErrCodeValidation {
			t.Fatalf("case %d: expected validation error, got %v", i, err)
		}
	}
	if store.runCreates != 0 {
		t.Fatalf("validation failures must not create runs: %d", store.runCreates)
	}
	if _, err := svc.RunBacktest(ctx, uuid.New(), uuid.New(), b.ID, baseBacktestReq(b, venueID, instrumentID, ds)); appCode(t, err) != domain.ErrCodeNotFound {
		t.Fatalf("foreign strategy should be not found: %v", err)
	}
}

func TestService_RunBacktest_NoDataAndRangeLimit(t *testing.T) {
	store, b, tenantID, venueID, ds := seedCompiledStrategy(t)
	instrumentID := uuid.New()
	svc := NewService(store, &fakeCompiler{})
	req := baseBacktestReq(b, venueID, instrumentID, ds)
	req.Symbol = "ETHUSDT"
	if _, err := svc.RunBacktest(context.Background(), b.CreatedBy, tenantID, b.ID, req); appCode(t, err) != domain.ErrCodeBotDataUnavailable {
		t.Fatalf("no data code: %v", err)
	}
	if store.runCreates != 0 {
		t.Fatalf("no-data error must not create a run")
	}
	svc.maxBars = 10
	if _, err := svc.RunBacktest(context.Background(), b.CreatedBy, tenantID, b.ID, baseBacktestReq(b, venueID, instrumentID, ds)); appCode(t, err) != domain.ErrCodeBotRangeTooLarge {
		t.Fatalf("range too large code: %v", err)
	}
	if store.runCreates != 0 {
		t.Fatalf("range error must not create a run")
	}
}

func TestService_RunBacktest_NoArtifactAndIntegrity(t *testing.T) {
	store, b, tenantID, venueID, ds := seedCompiledStrategy(t)
	instrumentID := uuid.New()
	svc := NewService(store, &fakeCompiler{})
	ctx := context.Background()

	// Remove artifact link.
	saved := store.strategies[b.ID].ArtifactID
	store.strategies[b.ID].ArtifactID = nil
	if _, err := svc.RunBacktest(ctx, b.CreatedBy, tenantID, b.ID, baseBacktestReq(b, venueID, instrumentID, ds)); appCode(t, err) != domain.ErrCodeBotArtifactMissing {
		t.Fatalf("missing artifact code: %v", err)
	}
	store.strategies[b.ID].ArtifactID = saved

	// Tamper wasm without changing sha.
	art := store.artifactsByID[*saved]
	art.Wasm = append([]byte(nil), art.Wasm...)
	art.Wasm[len(art.Wasm)-1] ^= 0xff
	if _, err := svc.RunBacktest(ctx, b.CreatedBy, tenantID, b.ID, baseBacktestReq(b, venueID, instrumentID, ds)); appCode(t, err) != domain.ErrCodeBotArtifactIntegrity {
		t.Fatalf("integrity code: %v", err)
	}
	if store.runCreates != 0 {
		t.Fatalf("artifact errors must not create runs")
	}
}

func TestService_RunBacktest_ReplayFailureMarksRunFailed(t *testing.T) {
	store := newFakeStore()
	tenantID, userID := uuid.New(), uuid.New()
	venueID, instrumentID := uuid.New(), uuid.New()
	ds, candles := loadFixtureData(t)
	now := time.Now().UTC()
	b := &StrategyBot{ID: uuid.New(), TenantID: tenantID, Name: "oom", Symbol: ds.Symbol, Source: "x", Params: map[string]float64{}, Status: StatusDraft, Mode: ModePaper, CreatedBy: userID, CreatedAt: now, UpdatedAt: now}
	store.strategies[b.ID] = cloneStrategy(b)
	store.candles[fakeSeriesKey{venueID: venueID, symbol: ds.Symbol, timeframe: ds.Timeframe}] = candles
	svc := NewService(store, &fakeCompiler{artifact: fixtureArtifact(t, "oom.wasm")})
	if _, err := svc.CompileStrategy(context.Background(), b.CreatedBy, b.ID); err != nil {
		t.Fatalf("compile: %v", err)
	}
	req := baseBacktestReq(b, venueID, instrumentID, ds)
	_, err := svc.RunBacktest(context.Background(), b.CreatedBy, tenantID, b.ID, req)
	if appCode(t, err) != domain.ErrCodeBotBacktestFailed {
		t.Fatalf("replay failure code: %v", err)
	}
	if store.runCreates != 1 {
		t.Fatalf("failed run should be persisted: %d", store.runCreates)
	}
	for _, run := range store.runs {
		if run.Status != RunStatusFailed || run.FinishedAt == nil {
			t.Fatalf("run should be FAILED: %+v", run)
		}
	}
}

func TestService_RunBacktest_RiskFailNoTrades(t *testing.T) {
	store, b, tenantID, venueID, ds := seedCompiledStrategy(t)
	instrumentID := uuid.New()
	svc := NewService(store, &fakeCompiler{})
	ctx := context.Background()
	qty := map[string]float64{"qty": 1000}
	if _, err := svc.UpdateStrategy(ctx, b.CreatedBy, b.ID, UpdateStrategyRequest{Params: &qty}); err != nil {
		t.Fatalf("update params: %v", err)
	}
	req := baseBacktestReq(b, venueID, instrumentID, ds)
	req.InitialEquity = 1_000_000
	res, err := svc.RunBacktest(ctx, b.CreatedBy, tenantID, b.ID, req)
	if err != nil {
		t.Fatalf("RunBacktest: %v", err)
	}
	if len(res.Trades) != 0 || store.runCreates != 1 {
		t.Fatalf("risk fail must produce 0 trades and still complete run: trades=%d runs=%d", len(res.Trades), store.runCreates)
	}
	for _, p := range res.Equity {
		if p.Equity != 1_000_000 {
			t.Fatalf("equity should stay flat 1000000: %v", p.Equity)
		}
	}
}

func TestService_RunBacktest_P2BookImpactAndTicks(t *testing.T) {
	store, b, tenantID, venueID, ds := seedCompiledStrategy(t)
	instrumentID := uuid.New()
	key := fakeSeriesKey{venueID: venueID, symbol: b.Symbol}
	store.books[key] = []*data.BookSnapshotRecord{{
		VenueID: venueID, Symbol: b.Symbol, TS: time.UnixMilli(ds.Candles[59].TS).UTC(),
		Bids: []data.BookLevel{{Price: 120, Qty: 10}},
		Asks: []data.BookLevel{{Price: 121, Qty: 10}},
	}}
	store.tapes[key] = []data.TapeTrade{{
		VenueID: venueID, Symbol: b.Symbol, TS: time.UnixMilli(ds.Candles[0].TS + 1000).UTC(),
		Price: 100, Qty: 1, Side: "buy", Aggressor: true,
	}}
	store.funding = []data.FundingSnapshot{{
		ObservedAt: time.UnixMilli(ds.Candles[0].TS).UTC(), FundingRate: 0.0001, OpenInterest: 123, MarkPrice: 100,
	}}
	svc := NewService(store, &fakeCompiler{})
	req := baseBacktestReq(b, venueID, instrumentID, ds)
	res, err := svc.RunBacktest(context.Background(), b.CreatedBy, tenantID, b.ID, req)
	if err != nil {
		t.Fatalf("RunBacktest: %v", err)
	}
	if len(res.Trades) != 8 {
		t.Fatalf("trades=%d want 8", len(res.Trades))
	}
	wantPrice := 120 * (1 - 5.0/1e4)
	if math.Abs(res.Trades[0].Price-wantPrice) > 1e-9 {
		t.Fatalf("P2 impact fill price=%v want %v (book bid walk)", res.Trades[0].Price, wantPrice)
	}
}
