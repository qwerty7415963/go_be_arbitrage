//go:build integration

package strategybot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/abi"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/compile"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/data"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/state"
)

func integrationPoolSB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	host := os.Getenv("ARBITRAGE_DB_HOST")
	if host == "" {
		host = "localhost"
	}
	port := os.Getenv("ARBITRAGE_DB_PORT")
	if port == "" {
		port = "5433"
	}
	dbName := os.Getenv("ARBITRAGE_DB_NAME")
	if dbName == "" {
		dbName = "arbitrage_test"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, fmt.Sprintf("postgres://test:test@%s:%s/%s?sslmode=disable", host, port, dbName))
	if err != nil {
		t.Skipf("integration DB unavailable: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Skipf("integration DB unreachable: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

type sbotITSeed struct {
	pool         *pgxpool.Pool
	tenantID     uuid.UUID
	userID       uuid.UUID
	venueID      uuid.UUID
	instrumentID uuid.UUID
	ds           fixtureData
}

func seedSbotIT(t *testing.T) *sbotITSeed {
	t.Helper()
	pool := integrationPoolSB(t)
	ctx := context.Background()
	run := time.Now().UnixNano()
	tenantID, userID := uuid.New(), uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO tenants (id, name) VALUES ($1, $2)`, tenantID, fmt.Sprintf("sbot-it-%d", run)); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, tenant_id, email, password_hash) VALUES ($1, $2, $3, 'x')`,
		userID, tenantID, fmt.Sprintf("sbot-it-%d@test.com", run)); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	var venueID uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO venues (code, name, venue_type) VALUES ($1, 'Sbot IT Venue', 'CEX') RETURNING id`,
		fmt.Sprintf("sbot-it-%d", run)).Scan(&venueID); err != nil {
		t.Fatalf("seed venue: %v", err)
	}
	var instrumentID uuid.UUID
	if err := pool.QueryRow(ctx, `
		INSERT INTO instruments (canonical_symbol, base_asset, quote_asset, instrument_type, price_tick, quantity_step)
		VALUES ($1, 'BTC', 'USDT', 'PERP', '0.1', '0.001') RETURNING id`,
		fmt.Sprintf("SBOTIT-%d", run)).Scan(&instrumentID); err != nil {
		t.Fatalf("seed instrument: %v", err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = pool.Exec(bg, `DELETE FROM strategy_bots WHERE created_by = $1 OR tenant_id = $2`, userID, tenantID)
		_, _ = pool.Exec(bg, `DELETE FROM instrument_liquidity WHERE venue_id = $1`, venueID)
		_, _ = pool.Exec(bg, `DELETE FROM venue_fee_schedule WHERE venue_id = $1`, venueID)
		_, _ = pool.Exec(bg, `DELETE FROM ohlcv WHERE venue_id = $1`, venueID)
		_, _ = pool.Exec(bg, `DELETE FROM instruments WHERE id = $1`, instrumentID)
		_, _ = pool.Exec(bg, `DELETE FROM venues WHERE id = $1`, venueID)
		_, _ = pool.Exec(bg, `DELETE FROM users WHERE id = $1`, userID)
		_, _ = pool.Exec(bg, `DELETE FROM tenants WHERE id = $1`, tenantID)
	})

	ds, _ := loadFixtureData(t)
	rows := make([]data.OHLCV, len(ds.Candles))
	for i, c := range ds.Candles {
		rows[i] = data.OHLCV{
			VenueID: venueID, Symbol: ds.Symbol, Timeframe: ds.Timeframe,
			TS: time.UnixMilli(c.TS).UTC(), O: c.O, H: c.H, L: c.L, C: c.C, V: c.V,
		}
	}
	if _, err := data.NewRepository(pool).Upsert(ctx, rows); err != nil {
		t.Fatalf("seed ohlcv: %v", err)
	}
	return &sbotITSeed{
		pool: pool, tenantID: tenantID, userID: userID,
		venueID: venueID, instrumentID: instrumentID, ds: ds,
	}
}

func (s *sbotITSeed) seedFeeAndLiquidity(t *testing.T, takerBps int, avgImpactBps float64) {
	t.Helper()
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO venue_fee_schedule (venue_id, taker_bps, maker_bps)
		VALUES ($1, $2, 2)
		ON CONFLICT (venue_id) DO UPDATE SET taker_bps = EXCLUDED.taker_bps, updated_at = NOW()`, s.venueID, takerBps); err != nil {
		t.Fatalf("seed fee schedule: %v", err)
	}
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO instrument_liquidity (venue_id, instrument_id, avg_spread_bps, avg_impact_bps)
		VALUES ($1, $2, 1.5, $3)
		ON CONFLICT (venue_id, instrument_id) DO UPDATE SET avg_impact_bps = EXCLUDED.avg_impact_bps, updated_at = NOW()`,
		s.venueID, s.instrumentID, avgImpactBps); err != nil {
		t.Fatalf("seed liquidity: %v", err)
	}
}

func setupCompiledIT(t *testing.T) (*Service, *Repository, *sbotITSeed, *StrategyDetail, *ArtifactMeta, *StrategyBot) {
	t.Helper()
	seed := seedSbotIT(t)
	repo := NewRepository(seed.pool)
	svc := NewService(repo, compile.NewNodeCompiler())
	ctx := context.Background()
	source := string(readFixtureFile(t, "sma_cross.asc"))
	detail, err := svc.CreateStrategy(ctx, seed.userID, seed.tenantID, CreateStrategyRequest{
		Name: "SMA IT", Symbol: seed.ds.Symbol, Source: source, Params: map[string]float64{"qty": 0.1},
	})
	if err != nil {
		t.Fatalf("CreateStrategy: %v", err)
	}
	meta, err := svc.CompileStrategy(ctx, seed.userID, detail.ID)
	if errors.Is(err, compile.ErrBackendUnavailable) {
		t.Skipf("compile backend unavailable: %v", err)
	}
	if err != nil {
		t.Fatalf("CompileStrategy: %v", err)
	}
	b, err := repo.GetStrategy(ctx, seed.userID, detail.ID)
	if err != nil {
		t.Fatalf("GetStrategy after compile: %v", err)
	}
	return svc, repo, seed, detail, meta, b
}

func TestIntegrationStrategyBot_CompileBacktestFlow(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}
	svc, repo, seed, detail, meta, b := setupCompiledIT(t)
	seed.seedFeeAndLiquidity(t, 5, 10)
	ctx := context.Background()

	fixtureWasm := readFixtureFile(t, "sma_cross.wasm")
	if meta.SHA256 != compile.SHA256Hex(fixtureWasm) {
		t.Fatalf("compiled sha %s != committed fixture sha %s", meta.SHA256, compile.SHA256Hex(fixtureWasm))
	}
	if meta.SchemaVersion != 1 || meta.CompilerVersion != compile.PinnedCompilerVersion {
		t.Fatalf("artifact meta=%+v", meta)
	}
	gotDetail, err := svc.GetStrategy(ctx, seed.userID, detail.ID)
	if err != nil || gotDetail.Status != StatusCompiled || gotDetail.Artifact == nil {
		t.Fatalf("detail after compile: %+v err=%v", gotDetail, err)
	}
	art, err := repo.GetArtifactByID(ctx, *b.ArtifactID)
	if err != nil {
		t.Fatalf("GetArtifactByID: %v", err)
	}
	if _, err := compile.Load(art.Wasm, art.SHA256); err != nil {
		t.Fatalf("artifact load verify: %v", err)
	}

	req := baseBacktestReq(b, seed.venueID, seed.instrumentID, seed.ds)
	res, err := svc.RunBacktest(ctx, seed.userID, seed.tenantID, b.ID, req)
	if err != nil {
		t.Fatalf("RunBacktest: %v", err)
	}
	if res.Status != RunStatusCompleted || len(res.Trades) != 8 || len(res.Equity) != 180 || res.Metrics.TradeCount != 8 {
		t.Fatalf("backtest result: status=%s trades=%d equity=%d metrics=%+v", res.Status, len(res.Trades), len(res.Equity), res.Metrics)
	}
	wantPrice := seed.ds.Candles[59].O * (1 - 10.0/1e4) * (1 - 5.0/1e4)
	if math.Abs(res.Trades[0].Price-wantPrice) > 1e-9 {
		t.Fatalf("first trade price=%v want %v", res.Trades[0].Price, wantPrice)
	}
	for _, v := range []float64{res.Metrics.TotalReturn, res.Metrics.WinRate, res.Metrics.ProfitFactor, res.Metrics.MaxDrawdown, res.Metrics.Sharpe} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			t.Fatalf("non-finite metric: %+v", res.Metrics)
		}
	}
	if res.Metrics.WinRate < 0 || res.Metrics.WinRate > 1 || res.Metrics.MaxDrawdown < 0 || res.Metrics.MaxDrawdown > 1 {
		t.Fatalf("metrics out of bounds: %+v", res.Metrics)
	}

	persisted, err := svc.GetBacktest(ctx, seed.userID, res.RunID)
	if err != nil {
		t.Fatalf("GetBacktest: %v", err)
	}
	if persisted.RunID != res.RunID || persisted.Status != RunStatusCompleted || persisted.Metrics != res.Metrics {
		t.Fatalf("persisted result mismatch: %+v", persisted)
	}
	if len(persisted.Trades) != 8 || len(persisted.Equity) != 180 {
		t.Fatalf("persisted collections: trades=%d equity=%d", len(persisted.Trades), len(persisted.Equity))
	}
	dbTrades, err := repo.ListBacktestTrades(ctx, seed.userID, res.RunID)
	if err != nil || len(dbTrades) != 8 {
		t.Fatalf("DB trades=%d err=%v", len(dbTrades), err)
	}
	dbEquity, err := repo.ListBacktestEquity(ctx, seed.userID, res.RunID)
	if err != nil || len(dbEquity) != 180 {
		t.Fatalf("DB equity=%d err=%v", len(dbEquity), err)
	}
	runRow, err := repo.GetBacktestRun(ctx, seed.userID, res.RunID)
	if err != nil || runRow.Status != RunStatusCompleted || runRow.FinishedAt == nil || runRow.StartedAt == nil {
		t.Fatalf("run row=%+v err=%v", runRow, err)
	}

	// SBOT-D-01: same input twice -> identical metrics/trades/equity.
	res2, err := svc.RunBacktest(ctx, seed.userID, seed.tenantID, b.ID, req)
	if err != nil {
		t.Fatalf("second RunBacktest: %v", err)
	}
	if res2.RunID == res.RunID {
		t.Fatalf("second run reused run id")
	}
	payload := func(r *BacktestResult) []byte {
		raw, mErr := json.Marshal(struct {
			Metrics BacktestMetrics       `json:"metrics"`
			Trades  []BacktestTrade       `json:"trades"`
			Equity  []BacktestEquityPoint `json:"equity"`
		}{r.Metrics, r.Trades, r.Equity})
		if mErr != nil {
			t.Fatalf("marshal result: %v", mErr)
		}
		return raw
	}
	if string(payload(res)) != string(payload(res2)) {
		t.Fatalf("two identical backtests differ")
	}

	// Editing source invalidates artifact; deleting removes the strategy.
	newSource := string(readFixtureFile(t, "probe.asc"))
	updated, err := svc.UpdateStrategy(ctx, seed.userID, detail.ID, UpdateStrategyRequest{Source: &newSource})
	if err != nil || updated.Status != StatusDraft || updated.ArtifactID != nil {
		t.Fatalf("source update: %+v err=%v", updated, err)
	}
	if err := svc.DeleteStrategy(ctx, seed.userID, detail.ID); err != nil {
		t.Fatalf("delete strategy: %v", err)
	}
	if _, err := svc.GetStrategy(ctx, seed.userID, detail.ID); appCode(t, err) != domain.ErrCodeNotFound {
		t.Fatalf("deleted strategy should be gone: %v", err)
	}
}

func TestIntegrationStrategyBot_RiskFailNoFill(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}
	svc, repo, seed, _, _, b := setupCompiledIT(t)
	ctx := context.Background()
	qty := map[string]float64{"qty": 1000}
	if _, err := svc.UpdateStrategy(ctx, seed.userID, b.ID, UpdateStrategyRequest{Params: &qty}); err != nil {
		t.Fatalf("update params: %v", err)
	}
	req := baseBacktestReq(b, seed.venueID, seed.instrumentID, seed.ds)
	req.InitialEquity = 1_000_000
	res, err := svc.RunBacktest(ctx, seed.userID, seed.tenantID, b.ID, req)
	if err != nil {
		t.Fatalf("RunBacktest: %v", err)
	}
	if len(res.Trades) != 0 || res.Metrics.TradeCount != 0 {
		t.Fatalf("risk-failed intents must not fill: %+v", res.Trades)
	}
	for _, p := range res.Equity {
		if p.Equity != 1_000_000 {
			t.Fatalf("equity should remain flat 1000000: %v", p.Equity)
		}
	}
	trades, err := repo.ListBacktestTrades(ctx, seed.userID, res.RunID)
	if err != nil || len(trades) != 0 {
		t.Fatalf("DB trades=%d err=%v", len(trades), err)
	}
}

func TestIntegrationStrategyBot_ArtifactTamperRejected(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}
	svc, repo, seed, _, _, b := setupCompiledIT(t)
	ctx := context.Background()
	art, err := repo.GetArtifactByID(ctx, *b.ArtifactID)
	if err != nil {
		t.Fatalf("GetArtifactByID: %v", err)
	}
	original := append([]byte(nil), art.Wasm...)
	tampered := append([]byte(nil), art.Wasm...)
	tampered[len(tampered)-1] ^= 0xff
	if _, err := seed.pool.Exec(ctx, `UPDATE strategy_artifacts SET wasm = $2 WHERE id = $1`, art.ID, tampered); err != nil {
		t.Fatalf("tamper artifact: %v", err)
	}
	defer func() {
		_, _ = seed.pool.Exec(context.Background(), `UPDATE strategy_artifacts SET wasm = $2 WHERE id = $1`, art.ID, original)
	}()
	req := baseBacktestReq(b, seed.venueID, seed.instrumentID, seed.ds)
	_, err = svc.RunBacktest(ctx, seed.userID, seed.tenantID, b.ID, req)
	if appCode(t, err) != domain.ErrCodeBotArtifactIntegrity {
		t.Fatalf("tampered artifact code=%v want BOT-005", err)
	}
	var runs int
	if err := seed.pool.QueryRow(ctx, `SELECT COUNT(*) FROM backtest_runs WHERE strategy_id = $1`, b.ID).Scan(&runs); err != nil {
		t.Fatalf("count runs: %v", err)
	}
	if runs != 0 {
		t.Fatalf("tampered artifact must not create a run, got %d", runs)
	}
}

func TestIntegrationStrategyBot_RepositoryTenantScopeAndDefaults(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}
	seed := seedSbotIT(t)
	repo := NewRepository(seed.pool)
	ctx := context.Background()

	now := time.Now().UTC()
	b := &StrategyBot{
		ID: uuid.New(), TenantID: seed.tenantID, Name: "repo", Symbol: seed.ds.Symbol,
		Source: "src", Params: map[string]float64{"qty": 0.1}, Status: StatusDraft, Mode: ModePaper,
		CreatedBy: seed.userID, CreatedAt: now, UpdatedAt: now,
	}
	if err := repo.CreateStrategy(ctx, b); err != nil {
		t.Fatalf("CreateStrategy: %v", err)
	}
	otherOwner := uuid.New()
	if _, err := repo.GetStrategy(ctx, otherOwner, b.ID); appCode(t, err) != domain.ErrCodeNotFound {
		t.Fatalf("cross-tenant get: %v", err)
	}
	rows, total, err := repo.ListStrategies(ctx, otherOwner, 20, 0)
	if err != nil || total != 0 || len(rows) != 0 {
		t.Fatalf("cross-tenant list: total=%d len=%d err=%v", total, len(rows), err)
	}
	rows, total, err = repo.ListStrategies(ctx, seed.userID, 20, 0)
	if err != nil || total != 1 || len(rows) != 1 || rows[0].Params["qty"] != 0.1 {
		t.Fatalf("list: total=%d rows=%+v err=%v", total, rows, err)
	}
	if art, err := repo.GetArtifactBySHA(ctx, "no-such-sha"); err != nil || art != nil {
		t.Fatalf("GetArtifactBySHA unknown: %v %v", art, err)
	}
	if _, ok, err := repo.VenueTakerBps(ctx, seed.venueID); err != nil || ok {
		t.Fatalf("missing fee schedule should be ok=false: ok=%v err=%v", ok, err)
	}
	if _, ok, err := repo.InstrumentLiquidity(ctx, seed.venueID, seed.instrumentID); err != nil || ok {
		t.Fatalf("missing liquidity should be ok=false: ok=%v err=%v", ok, err)
	}
	seed.seedFeeAndLiquidity(t, 4, 9.5)
	if bps, ok, err := repo.VenueTakerBps(ctx, seed.venueID); err != nil || !ok || bps != 4 {
		t.Fatalf("fee schedule: bps=%d ok=%v err=%v", bps, ok, err)
	}
	if avg, ok, err := repo.InstrumentLiquidity(ctx, seed.venueID, seed.instrumentID); err != nil || !ok || avg != 9.5 {
		t.Fatalf("liquidity: avg=%v ok=%v err=%v", avg, ok, err)
	}
	if err := repo.DeleteStrategy(ctx, otherOwner, b.ID); appCode(t, err) != domain.ErrCodeNotFound {
		t.Fatalf("cross-tenant delete: %v", err)
	}
	if err := repo.DeleteStrategy(ctx, seed.userID, b.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
}

func TestIntegrationStrategyBot_SessionStoreAndOutbox(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}
	seed := seedSbotIT(t)
	repo := NewRepository(seed.pool)
	ctx := context.Background()
	now := time.Now().UTC()

	strat := &StrategyBot{
		ID: uuid.New(), TenantID: seed.tenantID, Name: "session-it", Symbol: seed.ds.Symbol,
		Source: "x", Params: map[string]float64{}, Status: StatusDraft, Mode: ModePaper,
		CreatedBy: seed.userID, CreatedAt: now, UpdatedAt: now,
	}
	if err := repo.CreateStrategy(ctx, strat); err != nil {
		t.Fatalf("CreateStrategy: %v", err)
	}
	sess := &state.Session{
		ID: uuid.New(), StrategyID: strat.ID, TenantID: seed.tenantID, OwnerID: seed.userID, Mode: state.ModePaper,
		Status: state.StatusRunning, VenueID: seed.venueID, InstrumentID: seed.instrumentID, StartedAt: &now,
	}
	if err := repo.CreateSession(ctx, sess); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	active, err := repo.GetActiveSessionByStrategy(ctx, seed.userID, strat.ID)
	if err != nil || active == nil || active.ID != sess.ID {
		t.Fatalf("GetActiveSessionByStrategy=%+v err=%v", active, err)
	}
	if _, err := repo.GetSession(ctx, uuid.New(), sess.ID); err == nil {
		t.Fatalf("cross-tenant GetSession should fail")
	}

	intent := abi.Intent{Type: "market", Side: "buy", Symbol: seed.ds.Symbol, Quantity: 0.1, ClientRef: "s-1"}
	entry, err := state.BuildOutboxEntry(sess.ID, "cid-it-1", intent)
	if err != nil {
		t.Fatalf("BuildOutboxEntry: %v", err)
	}
	ev, err := state.NewBarEvent(sess.ID, 1, seed.ds.Symbol, seed.ds.Timeframe, seed.ds.Candles[0].TS)
	if err != nil {
		t.Fatalf("NewBarEvent: %v", err)
	}
	ckpt := &state.Checkpoint{SessionID: sess.ID, SchemaVersion: 1, State: []byte{9, 8, 7}, EventCursor: 1, CreatedAt: now}
	if err := repo.CommitStep(ctx, ckpt, []state.Event{ev}, []state.OutboxEntry{*entry}); err != nil {
		t.Fatalf("CommitStep: %v", err)
	}
	if err := repo.CommitStep(ctx, nil, nil, []state.OutboxEntry{*entry}); err != nil {
		t.Fatalf("duplicate CommitStep: %v", err)
	}
	latest, err := repo.LatestCheckpoint(ctx, seed.userID, sess.ID)
	if err != nil || latest == nil || latest.EventCursor != 1 || len(latest.State) != 3 || latest.State[0] != 9 {
		t.Fatalf("LatestCheckpoint=%+v err=%v", latest, err)
	}
	events, err := repo.ListEventsAfter(ctx, seed.userID, sess.ID, 0, 0)
	if err != nil || len(events) != 1 || events[0].Seq != 1 || events[0].Type != state.EventBar {
		t.Fatalf("ListEventsAfter=%+v err=%v", events, err)
	}
	count, err := repo.CountOutbox(ctx, seed.userID, sess.ID)
	if err != nil || count != 1 {
		t.Fatalf("CountOutbox=%d err=%v want 1", count, err)
	}
	pending, err := repo.ListPendingOutbox(ctx, nil, &sess.ID, 10)
	if err != nil || len(pending) != 1 {
		t.Fatalf("ListPendingOutbox=%+v err=%v", pending, err)
	}
	attempts, err := repo.IncrementOutboxAttempts(ctx, entry.ID)
	if err != nil || attempts != 1 {
		t.Fatalf("IncrementOutboxAttempts=%d err=%v", attempts, err)
	}
	if err := repo.MarkOutboxSent(ctx, entry.ID, now); err != nil {
		t.Fatalf("MarkOutboxSent: %v", err)
	}
	pending, err = repo.ListPendingOutbox(ctx, nil, &sess.ID, 10)
	if err != nil || len(pending) != 0 {
		t.Fatalf("pending after sent=%+v err=%v", pending, err)
	}
	entries, err := repo.ListOutboxBySession(ctx, seed.userID, sess.ID, 10)
	if err != nil || len(entries) != 1 || entries[0].Status != state.OutboxSent || entries[0].SentAt == nil {
		t.Fatalf("outbox entries=%+v err=%v", entries, err)
	}
	ended := now.Add(time.Minute)
	sess.Status = state.StatusStopped
	sess.EndedAt = &ended
	if err := repo.UpdateSession(ctx, sess); err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}
	got, err := repo.GetSession(ctx, seed.userID, sess.ID)
	if err != nil || got.Status != state.StatusStopped || got.EndedAt == nil {
		t.Fatalf("GetSession after update=%+v err=%v", got, err)
	}
}
