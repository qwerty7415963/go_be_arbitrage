package strategybot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
	"github.com/qwerty7415963/go_be_arbitrage/internal/risk"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/abi"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/broker"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/compile"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/data"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/replay"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/state"
	strategywasm "github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/wasm"
)

// Service implements strategy-bot CRUD, compile, backtest and P3 sessions.
type Service struct {
	store    Store
	compiler compile.Compiler
	now      func() time.Time
	maxBars  int

	sessions         state.SessionStore
	riskEngine       *risk.Engine
	reconciler       state.Reconciler
	executionGateway broker.ExchangeGateway
	sessionMu        sync.Mutex
	runtimes         map[uuid.UUID]*sessionRuntime
}

// NewService builds the strategy-bot service.
func NewService(store Store, compiler compile.Compiler) *Service {
	s := &Service{
		store:      store,
		compiler:   compiler,
		now:        func() time.Time { return time.Now().UTC() },
		maxBars:    MaxBacktestBars,
		riskEngine: risk.NewEngine(risk.DefaultRiskConfig()),
		runtimes:   map[uuid.UUID]*sessionRuntime{},
	}
	if ss, ok := store.(state.SessionStore); ok {
		s.sessions = ss
	}
	return s
}

// WithSessionStore attaches the P3 session/checkpoint/outbox store (tests use
// state.MemoryStore; Repository implements it for PostgreSQL).
func (s *Service) WithSessionStore(ss state.SessionStore) *Service {
	s.sessions = ss
	return s
}

// WithRiskEngine overrides the shared pre-trade risk engine (kill switch).
func (s *Service) WithRiskEngine(e *risk.Engine) *Service {
	if e != nil {
		s.riskEngine = e
	}
	return s
}

// WithReconciler attaches the mandatory live reconciliation gate.
func (s *Service) WithReconciler(r state.Reconciler) *Service {
	s.reconciler = r
	return s
}

// WithExecutionGateway attaches the live execution gateway used by
// ExchangeBroker (tests inject fakes; production wraps internal/execution).
func (s *Service) WithExecutionGateway(g broker.ExchangeGateway) *Service {
	s.executionGateway = g
	return s
}

func validationErr(msg string) *domain.AppError {
	return domain.NewError(domain.ErrCodeValidation, msg)
}

func validateParams(in map[string]float64) (map[string]float64, error) {
	out := make(map[string]float64, len(in))
	for k, v := range in {
		name := strings.TrimSpace(k)
		if name == "" {
			return nil, validationErr("params keys must be non-empty")
		}
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, validationErr(fmt.Sprintf("params[%q] must be finite", name))
		}
		out[name] = v
	}
	return out, nil
}

func cloneParams(in map[string]float64) map[string]float64 {
	out := make(map[string]float64, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// CreateStrategy creates a DRAFT/PAPER strategy owned by ownerID (created_by).
// tenantID is stored best-effort when the JWT carries a tenant claim.
func (s *Service) CreateStrategy(ctx context.Context, ownerID, tenantID uuid.UUID, req CreateStrategyRequest) (*StrategyDetail, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, validationErr("name is required")
	}
	symbol := strings.TrimSpace(req.Symbol)
	if symbol == "" {
		return nil, validationErr("symbol is required")
	}
	if strings.TrimSpace(req.Source) == "" {
		return nil, validationErr("source is required")
	}
	params, err := validateParams(req.Params)
	if err != nil {
		return nil, err
	}
	now := s.now()
	b := &StrategyBot{
		ID:        uuid.New(),
		TenantID:  tenantID,
		Name:      name,
		Symbol:    symbol,
		Source:    req.Source,
		Params:    params,
		Status:    StatusDraft,
		Mode:      ModePaper,
		CreatedBy: ownerID,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := s.store.CreateStrategy(ctx, b); err != nil {
		return nil, err
	}
	return s.detail(ctx, b)
}

// ListStrategies lists ownerID's strategies with pagination.
func (s *Service) ListStrategies(ctx context.Context, ownerID uuid.UUID, page, pageSize int) ([]*StrategySummary, int, error) {
	if page < 1 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	rows, total, err := s.store.ListStrategies(ctx, ownerID, pageSize, (page-1)*pageSize)
	if err != nil {
		return nil, 0, err
	}
	out := make([]*StrategySummary, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.summary())
	}
	return out, total, nil
}

// GetStrategy returns strategy detail + artifact metadata for ownerID.
func (s *Service) GetStrategy(ctx context.Context, ownerID, id uuid.UUID) (*StrategyDetail, error) {
	b, err := s.store.GetStrategy(ctx, ownerID, id)
	if err != nil {
		return nil, err
	}
	return s.detail(ctx, b)
}

// UpdateStrategy updates mutable fields. Editing source invalidates the linked
// artifact and resets status to DRAFT.
func (s *Service) UpdateStrategy(ctx context.Context, ownerID, id uuid.UUID, req UpdateStrategyRequest) (*StrategyDetail, error) {
	if req.Name == nil && req.Symbol == nil && req.Source == nil && req.Params == nil {
		return nil, validationErr("at least one field is required")
	}
	b, err := s.store.GetStrategy(ctx, ownerID, id)
	if err != nil {
		return nil, err
	}
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			return nil, validationErr("name must not be empty")
		}
		b.Name = name
	}
	if req.Symbol != nil {
		symbol := strings.TrimSpace(*req.Symbol)
		if symbol == "" {
			return nil, validationErr("symbol must not be empty")
		}
		b.Symbol = symbol
	}
	if req.Source != nil {
		src := *req.Source
		if strings.TrimSpace(src) == "" {
			return nil, validationErr("source must not be empty")
		}
		if src != b.Source {
			b.Source = src
			b.Status = StatusDraft
			b.ArtifactID = nil
		}
	}
	if req.Params != nil {
		params, perr := validateParams(*req.Params)
		if perr != nil {
			return nil, perr
		}
		b.Params = params
	}
	b.UpdatedAt = s.now()
	if err := s.store.UpdateStrategy(ctx, b); err != nil {
		return nil, err
	}
	return s.detail(ctx, b)
}

// DeleteStrategy deletes an owner-scoped strategy (artifacts/runs cascade).
func (s *Service) DeleteStrategy(ctx context.Context, ownerID, id uuid.UUID) error {
	return s.store.DeleteStrategy(ctx, ownerID, id)
}

// CompileStrategy compiles the strategy source into a wasm artifact and links
// it to the strategy. Artifacts are content-addressed by SHA-256.
func (s *Service) CompileStrategy(ctx context.Context, ownerID, id uuid.UUID) (*ArtifactMeta, error) {
	b, err := s.store.GetStrategy(ctx, ownerID, id)
	if err != nil {
		return nil, err
	}
	if s.compiler == nil {
		return nil, domain.NewError(domain.ErrCodeBotCompileBackendUnavailable, "compile_backend_unavailable: compiler is not configured")
	}
	art, err := s.compiler.Build(ctx, b.Source)
	if err != nil {
		if errors.Is(err, compile.ErrBackendUnavailable) {
			return nil, domain.NewError(domain.ErrCodeBotCompileBackendUnavailable, err.Error()).WithErr(err)
		}
		var cerr *compile.CompileError
		if errors.As(err, &cerr) {
			out := strings.TrimSpace(cerr.Output)
			if out == "" {
				out = cerr.Error()
			}
			return nil, domain.NewError(domain.ErrCodeBotCompileFailed, "compile failed: "+out).WithErr(err)
		}
		return nil, domain.NewError(domain.ErrCodeBotCompileFailed, "compile failed: "+err.Error()).WithErr(err)
	}

	var stored *StrategyArtifact
	existing, err := s.store.GetArtifactBySHA(ctx, art.SHA256)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		stored = existing
	} else {
		newArt := &StrategyArtifact{
			ID:              uuid.New(),
			StrategyID:      b.ID,
			Source:          b.Source,
			Wasm:            art.Wasm,
			SHA256:          art.SHA256,
			CompilerVersion: art.CompilerVersion,
			SchemaVersion:   art.SchemaVersion,
			CreatedAt:       s.now(),
		}
		if err := s.store.CreateArtifact(ctx, newArt); err != nil {
			if !isUniqueViolation(err) {
				return nil, err
			}
			existing, gerr := s.store.GetArtifactBySHA(ctx, art.SHA256)
			if gerr != nil {
				return nil, gerr
			}
			if existing == nil {
				return nil, err
			}
			stored = existing
		} else {
			stored = newArt
		}
	}
	if err := s.store.SetStrategyArtifact(ctx, ownerID, b.ID, stored.ID); err != nil {
		return nil, err
	}
	return artifactMeta(stored), nil
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func (s *Service) detail(ctx context.Context, b *StrategyBot) (*StrategyDetail, error) {
	d := &StrategyDetail{
		ID:         b.ID,
		TenantID:   b.TenantID,
		Name:       b.Name,
		Symbol:     b.Symbol,
		Source:     b.Source,
		Params:     cloneParams(b.Params),
		Status:     b.Status,
		Mode:       b.Mode,
		ArtifactID: b.ArtifactID,
		CreatedBy:  b.CreatedBy,
		CreatedAt:  b.CreatedAt,
		UpdatedAt:  b.UpdatedAt,
	}
	if b.ArtifactID != nil {
		a, err := s.store.GetArtifactByID(ctx, *b.ArtifactID)
		if err != nil {
			var ae *domain.AppError
			if errors.As(err, &ae) && ae.Code == domain.ErrCodeBotArtifactMissing {
				return d, nil
			}
			return nil, err
		}
		d.Artifact = artifactMeta(a)
	}
	return d, nil
}

func normalizeBacktestRequest(req *BacktestRequest) error {
	if req.VenueID == uuid.Nil {
		return validationErr("venue_id is required")
	}
	if req.InstrumentID == uuid.Nil {
		return validationErr("instrument_id is required")
	}
	req.Symbol = strings.TrimSpace(req.Symbol)
	if req.Symbol == "" {
		return validationErr("symbol is required")
	}
	req.Timeframe = strings.TrimSpace(req.Timeframe)
	if _, err := data.ParseTimeframe(req.Timeframe); err != nil {
		return validationErr(fmt.Sprintf("invalid timeframe %q", req.Timeframe))
	}
	if req.From.IsZero() || req.To.IsZero() {
		return validationErr("from and to are required")
	}
	if !req.To.After(req.From) {
		return validationErr("to must be after from")
	}
	if math.IsNaN(req.InitialEquity) || math.IsInf(req.InitialEquity, 0) || req.InitialEquity <= 0 {
		return validationErr("initial_equity must be a positive finite number")
	}
	if req.FeeModel == "" {
		req.FeeModel = FeeModelVenue
	}
	if req.FeeModel != FeeModelVenue {
		return validationErr(`fee_model must be "venue"`)
	}
	if req.SlippageModel == "" {
		req.SlippageModel = SlippageModelBps
	}
	switch req.SlippageModel {
	case SlippageModelBps:
	case SlippageModelImpact:
		return validationErr(`slippage_model "impact" is reserved for P2`)
	default:
		return validationErr(`slippage_model must be "bps"`)
	}
	if req.SlippageBps != nil {
		if math.IsNaN(*req.SlippageBps) || math.IsInf(*req.SlippageBps, 0) || *req.SlippageBps < 0 {
			return validationErr("slippage_bps must be a non-negative finite number")
		}
	}
	return nil
}

// RunBacktest runs a synchronous P1 backtest, persists the run + trades +
// equity, and returns the result (contract v1.2 §4.8).
func (s *Service) RunBacktest(ctx context.Context, ownerID, tenantID, strategyID uuid.UUID, req BacktestRequest) (*BacktestResult, error) {
	if req.StrategyID != nil && *req.StrategyID != strategyID {
		return nil, validationErr("strategy_id does not match path id")
	}
	if err := normalizeBacktestRequest(&req); err != nil {
		return nil, err
	}
	b, err := s.store.GetStrategy(ctx, ownerID, strategyID)
	if err != nil {
		return nil, err
	}
	if b.ArtifactID == nil {
		return nil, domain.NewError(domain.ErrCodeBotArtifactMissing, "strategy has no compiled artifact; compile the strategy first")
	}
	art, err := s.store.GetArtifactByID(ctx, *b.ArtifactID)
	if err != nil {
		return nil, err
	}
	if _, err := compile.Load(art.Wasm, art.SHA256); err != nil {
		return nil, domain.NewError(domain.ErrCodeBotArtifactIntegrity, "artifact integrity check failed: "+err.Error()).WithErr(err)
	}

	feeModel := broker.MapFeeSchedule{}
	if bps, ok, err := s.store.VenueTakerBps(ctx, req.VenueID); err != nil {
		return nil, err
	} else if ok {
		feeModel[req.VenueID] = bps
	}

	liquidity := broker.MapLiquiditySchedule{}
	if req.SlippageBps == nil {
		if avg, ok, err := s.store.InstrumentLiquidity(ctx, req.VenueID, req.InstrumentID); err != nil {
			return nil, err
		} else if ok {
			liquidity[broker.InstrumentKey{VenueID: req.VenueID, InstrumentID: req.InstrumentID}] = avg
		}
	}
	slipModel := broker.FallbackBpsModel{OverrideBps: req.SlippageBps, Liquidity: liquidity}

	candles, err := s.store.ListOHLCVRange(ctx, req.VenueID, req.Symbol, req.Timeframe, req.From, req.To, s.maxBars+1)
	if err != nil {
		return nil, err
	}
	if len(candles) == 0 {
		return nil, domain.NewError(domain.ErrCodeBotDataUnavailable,
			fmt.Sprintf("no OHLCV data for symbol %s timeframe %s in requested range", req.Symbol, req.Timeframe))
	}
	if len(candles) > s.maxBars {
		return nil, domain.NewError(domain.ErrCodeBotRangeTooLarge,
			fmt.Sprintf("requested range exceeds %d bars; narrow from/to", s.maxBars))
	}

	// P2: load any extra stored timeframes for multi-TF strategies (bounded).
	candleSets := map[strategywasm.CandleKey][]abi.Candle{}
	timeframes, err := s.store.ListOHLCVTimeframes(ctx, req.VenueID, req.Symbol)
	if err != nil {
		return nil, err
	}
	for _, tf := range timeframes {
		if tf == req.Timeframe {
			continue
		}
		extra, lerr := s.store.ListOHLCVRange(ctx, req.VenueID, req.Symbol, tf, req.From, req.To, s.maxBars+1)
		if lerr != nil {
			return nil, lerr
		}
		if len(extra) == 0 || len(extra) > s.maxBars {
			continue
		}
		candleSets[strategywasm.CandleKey{Symbol: req.Symbol, Timeframe: tf}] = extra
	}
	books, err := s.store.ListBookSnapshotsRange(ctx, req.VenueID, req.Symbol, req.From, req.To, MaxBacktestBookSnapshots)
	if err != nil {
		return nil, err
	}
	tapes, err := s.store.ListTapeRange(ctx, req.VenueID, req.Symbol, req.From, req.To, MaxBacktestTapeRows)
	if err != nil {
		return nil, err
	}
	orderFlow := newReplayOrderFlow(req.Symbol, books, tapes)
	derivatives := &storeDerivatives{ctx: ctx, store: s.store, venueID: req.VenueID, instrumentID: req.InstrumentID}

	paramsRaw, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	started := s.now()
	run := &BacktestRun{
		ID:         uuid.New(),
		StrategyID: b.ID,
		TenantID:   tenantID,
		Status:     RunStatusRunning,
		Params:     paramsRaw,
		StartedAt:  &started,
		Metrics:    json.RawMessage("{}"),
	}
	if err := s.store.CreateBacktestRun(ctx, run); err != nil {
		return nil, err
	}

	res, err := replay.Run(ctx, replay.Options{
		Wasm:          art.Wasm,
		Symbol:        req.Symbol,
		Timeframe:     req.Timeframe,
		Candles:       candles,
		Params:        b.Params,
		InitialEquity: req.InitialEquity,
		TenantID:      tenantID,
		StrategyID:    b.ID,
		VenueID:       req.VenueID,
		InstrumentID:  req.InstrumentID,
		Fees:          feeModel,
		Slippage:      slipModel,
		CandleSets:    candleSets,
		OrderFlow:     orderFlow,
		Derivatives:   derivatives,
	})
	if err != nil {
		_ = s.store.FailBacktestRun(ctx, run.ID, s.now())
		return nil, domain.NewError(domain.ErrCodeBotBacktestFailed, "backtest failed: "+err.Error()).WithErr(err)
	}

	metrics := BacktestMetrics{
		TotalReturn:  res.Metrics.TotalReturn,
		WinRate:      res.Metrics.WinRate,
		ProfitFactor: res.Metrics.ProfitFactor,
		MaxDrawdown:  res.Metrics.MaxDrawdown,
		Sharpe:       res.Metrics.Sharpe,
		TradeCount:   res.Metrics.TradeCount,
	}
	metricsRaw, err := json.Marshal(metrics)
	if err != nil {
		_ = s.store.FailBacktestRun(ctx, run.ID, s.now())
		return nil, err
	}
	trades := make([]BacktestTrade, 0, len(res.Trades))
	for _, tr := range res.Trades {
		trades = append(trades, BacktestTrade{
			Seq: tr.Seq, TS: tr.TS, Symbol: tr.Symbol, Side: tr.Side,
			Qty: tr.Qty, Price: tr.Price, Fee: tr.Fee, PnL: tr.PnL,
		})
	}
	equity := make([]BacktestEquityPoint, 0, len(res.Equity))
	for _, p := range res.Equity {
		equity = append(equity, BacktestEquityPoint{TS: p.TS, Equity: p.Equity})
	}
	if err := s.store.CompleteBacktestRun(ctx, run.ID, metricsRaw, s.now(), trades, equity); err != nil {
		return nil, err
	}
	return &BacktestResult{
		RunID:   run.ID,
		Status:  RunStatusCompleted,
		Metrics: metrics,
		Equity:  equity,
		Trades:  trades,
	}, nil
}

// GetBacktest returns persisted run metrics + equity + trades scoped to owner.
func (s *Service) GetBacktest(ctx context.Context, ownerID, runID uuid.UUID) (*BacktestResult, error) {
	run, err := s.store.GetBacktestRun(ctx, ownerID, runID)
	if err != nil {
		return nil, err
	}
	var metrics BacktestMetrics
	if len(run.Metrics) > 0 {
		if err := json.Unmarshal(run.Metrics, &metrics); err != nil {
			return nil, fmt.Errorf("decode backtest metrics: %w", err)
		}
	}
	trades, err := s.store.ListBacktestTrades(ctx, ownerID, run.ID)
	if err != nil {
		return nil, err
	}
	equity, err := s.store.ListBacktestEquity(ctx, ownerID, run.ID)
	if err != nil {
		return nil, err
	}
	return &BacktestResult{
		RunID:   run.ID,
		Status:  run.Status,
		Metrics: metrics,
		Equity:  equity,
		Trades:  trades,
	}, nil
}
