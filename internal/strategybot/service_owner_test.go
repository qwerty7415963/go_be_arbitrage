package strategybot

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/state"
)

func TestService_OwnerScoping_NoTenantAndIsolation(t *testing.T) {
	store := newFakeStore()
	mem := state.NewMemoryStore()
	svc := NewService(store, &fakeCompiler{artifact: fixtureArtifact(t, "ack_probe.wasm")}).WithSessionStore(mem)
	ctx := context.Background()
	ownerA, ownerB := uuid.New(), uuid.New()
	venueID, instrumentID := uuid.New(), uuid.New()
	ds, candles := loadFixtureData(t)
	store.candles[fakeSeriesKey{venueID: venueID, symbol: ds.Symbol, timeframe: ds.Timeframe}] = candles

	// Self-registered owner A has no tenant claim (tenant_id stored NULL/zero).
	detail, err := svc.CreateStrategy(ctx, ownerA, uuid.Nil, CreateStrategyRequest{
		Name: "Self Registered", Symbol: ds.Symbol, Source: "export function on_init(): i32 { return 0; }",
	})
	if err != nil {
		t.Fatalf("CreateStrategy(no tenant): %v", err)
	}
	if detail.CreatedBy != ownerA || detail.TenantID != uuid.Nil {
		t.Fatalf("detail owner/tenant mismatch: %+v", detail)
	}
	if list, total, err := svc.ListStrategies(ctx, ownerA, 1, 20); err != nil || total != 1 || len(list) != 1 {
		t.Fatalf("owner A list: total=%d len=%d err=%v", total, len(list), err)
	}
	if list, total, err := svc.ListStrategies(ctx, ownerB, 1, 20); err != nil || total != 0 || len(list) != 0 {
		t.Fatalf("owner B list should be empty: total=%d len=%d err=%v", total, len(list), err)
	}

	// Owner B cannot read/update/delete/compile/backtest/start/stop owner A's strategy.
	if _, err := svc.GetStrategy(ctx, ownerB, detail.ID); appCode(t, err) != domain.ErrCodeNotFound {
		t.Fatalf("cross-owner get: %v", err)
	}
	newName := "hacked"
	if _, err := svc.UpdateStrategy(ctx, ownerB, detail.ID, UpdateStrategyRequest{Name: &newName}); appCode(t, err) != domain.ErrCodeNotFound {
		t.Fatalf("cross-owner update: %v", err)
	}
	if _, err := svc.CompileStrategy(ctx, ownerB, detail.ID); appCode(t, err) != domain.ErrCodeNotFound {
		t.Fatalf("cross-owner compile: %v", err)
	}
	if err := svc.DeleteStrategy(ctx, ownerB, detail.ID); appCode(t, err) != domain.ErrCodeNotFound {
		t.Fatalf("cross-owner delete: %v", err)
	}

	// Owner A compiles and backtests with no tenant claim.
	meta, err := svc.CompileStrategy(ctx, ownerA, detail.ID)
	if err != nil || meta.SHA256 == "" {
		t.Fatalf("compile owner A: %+v err=%v", meta, err)
	}
	req := BacktestRequest{
		StrategyID:    &detail.ID,
		VenueID:       venueID,
		InstrumentID:  instrumentID,
		Symbol:        ds.Symbol,
		Timeframe:     ds.Timeframe,
		From:          time.UnixMilli(ds.Candles[0].TS).UTC(),
		To:            time.UnixMilli(ds.Candles[len(ds.Candles)-1].TS).UTC(),
		InitialEquity: 10000,
	}
	if _, err := svc.RunBacktest(ctx, ownerB, uuid.Nil, detail.ID, req); appCode(t, err) != domain.ErrCodeNotFound {
		t.Fatalf("cross-owner backtest: %v", err)
	}
	res, err := svc.RunBacktest(ctx, ownerA, uuid.Nil, detail.ID, req)
	if err != nil {
		t.Fatalf("owner A backtest: %v", err)
	}
	if res.Status != RunStatusCompleted || res.Metrics.TradeCount != 1 {
		t.Fatalf("backtest result=%+v", res)
	}
	if _, err := svc.GetBacktest(ctx, ownerA, res.RunID); err != nil {
		t.Fatalf("owner A get backtest: %v", err)
	}
	if _, err := svc.GetBacktest(ctx, ownerB, res.RunID); appCode(t, err) != domain.ErrCodeNotFound {
		t.Fatalf("cross-owner get backtest: %v", err)
	}

	// Owner A starts a paper session with no tenant; owner B cannot see/stop it.
	sess, err := svc.StartSession(ctx, ownerA, uuid.Nil, detail.ID, StartSessionRequest{
		Mode: "PAPER", VenueID: venueID, InstrumentID: instrumentID,
	})
	if err != nil {
		t.Fatalf("owner A start session: %v", err)
	}
	if sess.Mode != state.ModePaper || sess.TenantID != uuid.Nil {
		t.Fatalf("session detail mismatch: %+v", sess)
	}
	if _, err := svc.GetSession(ctx, ownerA, sess.ID); err != nil {
		t.Fatalf("owner A get session: %v", err)
	}
	if _, err := svc.GetSession(ctx, ownerB, sess.ID); appCode(t, err) != domain.ErrCodeNotFound {
		t.Fatalf("cross-owner get session: %v", err)
	}
	if _, err := svc.StopSession(ctx, ownerB, detail.ID); appCode(t, err) != domain.ErrCodeNotFound {
		t.Fatalf("cross-owner stop session: %v", err)
	}
	if _, err := svc.StopSession(ctx, ownerA, detail.ID); err != nil {
		t.Fatalf("owner A stop session: %v", err)
	}

	// Owner A can delete; owner B still cannot see it.
	if err := svc.DeleteStrategy(ctx, ownerB, detail.ID); appCode(t, err) != domain.ErrCodeNotFound {
		t.Fatalf("cross-owner delete after flows: %v", err)
	}
	if err := svc.DeleteStrategy(ctx, ownerA, detail.ID); err != nil {
		t.Fatalf("owner A delete: %v", err)
	}
	if _, err := svc.GetStrategy(ctx, ownerA, detail.ID); appCode(t, err) != domain.ErrCodeNotFound {
		t.Fatalf("deleted strategy should be gone: %v", err)
	}
}
