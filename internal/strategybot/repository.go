package strategybot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/abi"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/data"
)

// Store is the persistence seam consumed by Service (implemented by
// *Repository). Handler tests use a fake ServiceAPI; service integration tests
// use *Repository against PostgreSQL.
type Store interface {
	CreateStrategy(ctx context.Context, s *StrategyBot) error
	GetStrategy(ctx context.Context, ownerID, id uuid.UUID) (*StrategyBot, error)
	ListStrategies(ctx context.Context, ownerID uuid.UUID, limit, offset int) ([]*StrategyBot, int, error)
	UpdateStrategy(ctx context.Context, s *StrategyBot) error
	DeleteStrategy(ctx context.Context, ownerID, id uuid.UUID) error

	GetArtifactBySHA(ctx context.Context, sha256 string) (*StrategyArtifact, error)
	GetArtifactByID(ctx context.Context, id uuid.UUID) (*StrategyArtifact, error)
	CreateArtifact(ctx context.Context, a *StrategyArtifact) error
	SetStrategyArtifact(ctx context.Context, ownerID, strategyID, artifactID uuid.UUID) error

	CreateBacktestRun(ctx context.Context, run *BacktestRun) error
	CompleteBacktestRun(ctx context.Context, runID uuid.UUID, metrics []byte, finishedAt time.Time, trades []BacktestTrade, equity []BacktestEquityPoint) error
	FailBacktestRun(ctx context.Context, runID uuid.UUID, finishedAt time.Time) error
	GetBacktestRun(ctx context.Context, ownerID, runID uuid.UUID) (*BacktestRun, error)
	ListBacktestTrades(ctx context.Context, ownerID, runID uuid.UUID) ([]BacktestTrade, error)
	ListBacktestEquity(ctx context.Context, ownerID, runID uuid.UUID) ([]BacktestEquityPoint, error)

	VenueTakerBps(ctx context.Context, venueID uuid.UUID) (bps int, ok bool, err error)
	InstrumentLiquidity(ctx context.Context, venueID, instrumentID uuid.UUID) (avgImpactBps float64, ok bool, err error)
	ListOHLCVRange(ctx context.Context, venueID uuid.UUID, symbol, timeframe string, from, to time.Time, limit int) ([]abi.Candle, error)
	ListOHLCVTimeframes(ctx context.Context, venueID uuid.UUID, symbol string) ([]string, error)
	ListBookSnapshotsRange(ctx context.Context, venueID uuid.UUID, symbol string, from, to time.Time, limit int) ([]*data.BookSnapshotRecord, error)
	ListTapeRange(ctx context.Context, venueID uuid.UUID, symbol string, from, to time.Time, limit int) ([]data.TapeTrade, error)
	LatestFundingAt(ctx context.Context, venueID, instrumentID uuid.UUID, at time.Time) (*data.FundingSnapshot, error)
}

// Repository is the pgx data layer for strategy-bot.
type Repository struct {
	pool  *pgxpool.Pool
	ohlcv *data.Repository
}

// NewRepository creates a strategy-bot repository.
func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{pool: pool, ohlcv: data.NewRepository(pool)}
}

// Repository implements Store.
var _ Store = (*Repository)(nil)

type rowScanner interface {
	Scan(dest ...any) error
}

const strategyColumns = `id, tenant_id, name, symbol, source, params, status, mode, artifact_id, created_by, created_at, updated_at`
const artifactColumns = `id, strategy_id, source, wasm, sha256, compiler_version, schema_version, created_at`

func normalizeParams(params map[string]float64) ([]byte, error) {
	if params == nil {
		return []byte("{}"), nil
	}
	return json.Marshal(params)
}

func nullableUUID(id uuid.UUID) any {
	if id == uuid.Nil {
		return nil
	}
	return id
}

func scanStrategy(row rowScanner) (*StrategyBot, error) {
	var s StrategyBot
	var paramsRaw []byte
	var tenantID *uuid.UUID
	if err := row.Scan(
		&s.ID, &tenantID, &s.Name, &s.Symbol, &s.Source, &paramsRaw,
		&s.Status, &s.Mode, &s.ArtifactID, &s.CreatedBy, &s.CreatedAt, &s.UpdatedAt,
	); err != nil {
		return nil, err
	}
	if tenantID != nil {
		s.TenantID = *tenantID
	}
	s.Params = map[string]float64{}
	if len(paramsRaw) > 0 {
		if err := json.Unmarshal(paramsRaw, &s.Params); err != nil {
			return nil, fmt.Errorf("decode strategy params: %w", err)
		}
	}
	if s.Params == nil {
		s.Params = map[string]float64{}
	}
	s.CreatedAt = s.CreatedAt.UTC()
	s.UpdatedAt = s.UpdatedAt.UTC()
	return &s, nil
}

func scanArtifact(row rowScanner) (*StrategyArtifact, error) {
	var a StrategyArtifact
	if err := row.Scan(
		&a.ID, &a.StrategyID, &a.Source, &a.Wasm, &a.SHA256,
		&a.CompilerVersion, &a.SchemaVersion, &a.CreatedAt,
	); err != nil {
		return nil, err
	}
	a.CreatedAt = a.CreatedAt.UTC()
	return &a, nil
}

// CreateStrategy inserts a strategy_bots row.
func (r *Repository) CreateStrategy(ctx context.Context, s *StrategyBot) error {
	params, err := normalizeParams(s.Params)
	if err != nil {
		return err
	}
	_, err = r.pool.Exec(ctx, `
		INSERT INTO strategy_bots (`+strategyColumns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
		s.ID, nullableUUID(s.TenantID), s.Name, s.Symbol, s.Source, params,
		s.Status, s.Mode, s.ArtifactID, s.CreatedBy, s.CreatedAt.UTC(), s.UpdatedAt.UTC())
	return err
}

// GetStrategy returns a strategy owned by ownerID (created_by).
func (r *Repository) GetStrategy(ctx context.Context, ownerID, id uuid.UUID) (*StrategyBot, error) {
	row := r.pool.QueryRow(ctx, `SELECT `+strategyColumns+` FROM strategy_bots WHERE id = $1 AND created_by = $2`, id, ownerID)
	s, err := scanStrategy(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.NewError(domain.ErrCodeNotFound, "strategy not found")
		}
		return nil, err
	}
	return s, nil
}

// ListStrategies lists strategies owned by ownerID with pagination metadata.
func (r *Repository) ListStrategies(ctx context.Context, ownerID uuid.UUID, limit, offset int) ([]*StrategyBot, int, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT `+strategyColumns+`
		FROM strategy_bots
		WHERE created_by = $1
		ORDER BY created_at DESC, id ASC
		LIMIT $2 OFFSET $3`, ownerID, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []*StrategyBot{}
	for rows.Next() {
		s, err := scanStrategy(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	var total int
	if err := r.pool.QueryRow(ctx, `SELECT COUNT(*)::int FROM strategy_bots WHERE created_by = $1`, ownerID).Scan(&total); err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

// UpdateStrategy persists a full strategy row scoped to its owner (created_by).
func (r *Repository) UpdateStrategy(ctx context.Context, s *StrategyBot) error {
	params, err := normalizeParams(s.Params)
	if err != nil {
		return err
	}
	tag, err := r.pool.Exec(ctx, `
		UPDATE strategy_bots
		SET name = $3, symbol = $4, source = $5, params = $6, status = $7, mode = $8,
		    artifact_id = $9, updated_at = $10
		WHERE id = $1 AND created_by = $2`,
		s.ID, s.CreatedBy, s.Name, s.Symbol, s.Source, params,
		s.Status, s.Mode, s.ArtifactID, s.UpdatedAt.UTC())
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return domain.NewError(domain.ErrCodeNotFound, "strategy not found")
	}
	return nil
}

// DeleteStrategy deletes a strategy scoped to its owner (created_by).
func (r *Repository) DeleteStrategy(ctx context.Context, ownerID, id uuid.UUID) error {
	tag, err := r.pool.Exec(ctx, `DELETE FROM strategy_bots WHERE id = $1 AND created_by = $2`, id, ownerID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return domain.NewError(domain.ErrCodeNotFound, "strategy not found")
	}
	return nil
}

// GetArtifactBySHA returns the content-addressed artifact or (nil, nil) when
// no artifact has that SHA-256.
func (r *Repository) GetArtifactBySHA(ctx context.Context, sha256 string) (*StrategyArtifact, error) {
	row := r.pool.QueryRow(ctx, `SELECT `+artifactColumns+` FROM strategy_artifacts WHERE sha256 = $1`, sha256)
	a, err := scanArtifact(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return a, nil
}

// GetArtifactByID returns an artifact by ID.
func (r *Repository) GetArtifactByID(ctx context.Context, id uuid.UUID) (*StrategyArtifact, error) {
	row := r.pool.QueryRow(ctx, `SELECT `+artifactColumns+` FROM strategy_artifacts WHERE id = $1`, id)
	a, err := scanArtifact(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.NewError(domain.ErrCodeBotArtifactMissing, "compiled artifact not found")
		}
		return nil, err
	}
	return a, nil
}

// CreateArtifact inserts a compiled artifact row.
func (r *Repository) CreateArtifact(ctx context.Context, a *StrategyArtifact) error {
	_, err := r.pool.Exec(ctx, `
		INSERT INTO strategy_artifacts (`+artifactColumns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		a.ID, a.StrategyID, a.Source, a.Wasm, a.SHA256,
		a.CompilerVersion, a.SchemaVersion, a.CreatedAt.UTC())
	return err
}

// SetStrategyArtifact links a compiled artifact and marks the strategy COMPILED.
func (r *Repository) SetStrategyArtifact(ctx context.Context, ownerID, strategyID, artifactID uuid.UUID) error {
	tag, err := r.pool.Exec(ctx, `
		UPDATE strategy_bots
		SET artifact_id = $3, status = $4, updated_at = NOW()
		WHERE id = $1 AND created_by = $2`,
		strategyID, ownerID, artifactID, StatusCompiled)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return domain.NewError(domain.ErrCodeNotFound, "strategy not found")
	}
	return nil
}

// CreateBacktestRun inserts a backtest_runs row.
func (r *Repository) CreateBacktestRun(ctx context.Context, run *BacktestRun) error {
	params := run.Params
	if len(params) == 0 {
		params = []byte("{}")
	}
	metrics := run.Metrics
	if len(metrics) == 0 {
		metrics = []byte("{}")
	}
	var started any
	if run.StartedAt != nil {
		started = run.StartedAt.UTC()
	}
	var finished any
	if run.FinishedAt != nil {
		finished = run.FinishedAt.UTC()
	}
	_, err := r.pool.Exec(ctx, `
		INSERT INTO backtest_runs (id, strategy_id, tenant_id, status, params, started_at, finished_at, metrics)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		run.ID, run.StrategyID, nullableUUID(run.TenantID), run.Status, params, started, finished, metrics)
	return err
}

// CompleteBacktestRun transactionally marks the run COMPLETED and persists its
// trades and equity curve.
func (r *Repository) CompleteBacktestRun(ctx context.Context, runID uuid.UUID, metrics []byte, finishedAt time.Time, trades []BacktestTrade, equity []BacktestEquityPoint) error {
	if len(metrics) == 0 {
		metrics = []byte("{}")
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `
		UPDATE backtest_runs
		SET status = $2, metrics = $3, finished_at = $4
		WHERE id = $1`, runID, RunStatusCompleted, metrics, finishedAt.UTC())
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return domain.NewError(domain.ErrCodeNotFound, "backtest run not found")
	}
	if len(trades) > 0 {
		batch := &pgx.Batch{}
		for _, tr := range trades {
			batch.Queue(`
				INSERT INTO backtest_trades (run_id, seq, ts, symbol, side, qty, price, fee, pnl)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
				runID, tr.Seq, tr.TS.UTC(), tr.Symbol, tr.Side, tr.Qty, tr.Price, tr.Fee, tr.PnL)
		}
		if err := execBatch(ctx, tx, batch, len(trades)); err != nil {
			return err
		}
	}
	if len(equity) > 0 {
		batch := &pgx.Batch{}
		for _, p := range equity {
			batch.Queue(`
				INSERT INTO backtest_equity (run_id, ts, equity)
				VALUES ($1, $2, $3)
				ON CONFLICT (run_id, ts) DO UPDATE SET equity = EXCLUDED.equity`,
				runID, p.TS.UTC(), p.Equity)
		}
		if err := execBatch(ctx, tx, batch, len(equity)); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func execBatch(ctx context.Context, tx pgx.Tx, batch *pgx.Batch, count int) error {
	br := tx.SendBatch(ctx, batch)
	for i := 0; i < count; i++ {
		if _, err := br.Exec(); err != nil {
			_ = br.Close()
			return err
		}
	}
	return br.Close()
}

// FailBacktestRun marks a run FAILED.
func (r *Repository) FailBacktestRun(ctx context.Context, runID uuid.UUID, finishedAt time.Time) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE backtest_runs SET status = $2, finished_at = $3 WHERE id = $1`,
		runID, RunStatusFailed, finishedAt.UTC())
	return err
}

// GetBacktestRun returns a run owned by ownerID (via strategy_bots.created_by).
func (r *Repository) GetBacktestRun(ctx context.Context, ownerID, runID uuid.UUID) (*BacktestRun, error) {
	var run BacktestRun
	var params, metrics []byte
	var tenantID *uuid.UUID
	err := r.pool.QueryRow(ctx, `
		SELECT br.id, br.strategy_id, br.tenant_id, br.status, br.params, br.started_at, br.finished_at, br.metrics
		FROM backtest_runs br
		JOIN strategy_bots sb ON sb.id = br.strategy_id
		WHERE br.id = $1 AND sb.created_by = $2`, runID, ownerID).Scan(
		&run.ID, &run.StrategyID, &tenantID, &run.Status, &params,
		&run.StartedAt, &run.FinishedAt, &metrics)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.NewError(domain.ErrCodeNotFound, "backtest not found")
		}
		return nil, err
	}
	if tenantID != nil {
		run.TenantID = *tenantID
	}
	run.Params = json.RawMessage(params)
	run.Metrics = json.RawMessage(metrics)
	if run.StartedAt != nil {
		t := run.StartedAt.UTC()
		run.StartedAt = &t
	}
	if run.FinishedAt != nil {
		t := run.FinishedAt.UTC()
		run.FinishedAt = &t
	}
	return &run, nil
}

// ListBacktestTrades returns trades for an owned run ordered by seq.
func (r *Repository) ListBacktestTrades(ctx context.Context, ownerID, runID uuid.UUID) ([]BacktestTrade, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT bt.seq, bt.ts, bt.symbol, bt.side, bt.qty, bt.price, bt.fee, bt.pnl
		FROM backtest_trades bt
		JOIN backtest_runs br ON br.id = bt.run_id
		JOIN strategy_bots sb ON sb.id = br.strategy_id
		WHERE bt.run_id = $1 AND sb.created_by = $2
		ORDER BY bt.seq ASC`, runID, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BacktestTrade{}
	for rows.Next() {
		var tr BacktestTrade
		if err := rows.Scan(&tr.Seq, &tr.TS, &tr.Symbol, &tr.Side, &tr.Qty, &tr.Price, &tr.Fee, &tr.PnL); err != nil {
			return nil, err
		}
		tr.TS = tr.TS.UTC()
		out = append(out, tr)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ListBacktestEquity returns the equity curve for an owned run ordered by ts.
func (r *Repository) ListBacktestEquity(ctx context.Context, ownerID, runID uuid.UUID) ([]BacktestEquityPoint, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT be.ts, be.equity
		FROM backtest_equity be
		JOIN backtest_runs br ON br.id = be.run_id
		JOIN strategy_bots sb ON sb.id = br.strategy_id
		WHERE be.run_id = $1 AND sb.created_by = $2
		ORDER BY be.ts ASC`, runID, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BacktestEquityPoint{}
	for rows.Next() {
		var p BacktestEquityPoint
		if err := rows.Scan(&p.TS, &p.Equity); err != nil {
			return nil, err
		}
		p.TS = p.TS.UTC()
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// VenueTakerBps returns venue_fee_schedule.taker_bps when a row exists.
func (r *Repository) VenueTakerBps(ctx context.Context, venueID uuid.UUID) (int, bool, error) {
	var bps int
	err := r.pool.QueryRow(ctx, `SELECT taker_bps FROM venue_fee_schedule WHERE venue_id = $1`, venueID).Scan(&bps)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, false, nil
		}
		return 0, false, err
	}
	return bps, true, nil
}

// InstrumentLiquidity returns instrument_liquidity.avg_impact_bps when present
// and non-null.
func (r *Repository) InstrumentLiquidity(ctx context.Context, venueID, instrumentID uuid.UUID) (float64, bool, error) {
	var avg *float64
	err := r.pool.QueryRow(ctx, `
		SELECT avg_impact_bps FROM instrument_liquidity
		WHERE venue_id = $1 AND instrument_id = $2`, venueID, instrumentID).Scan(&avg)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, false, nil
		}
		return 0, false, err
	}
	if avg == nil {
		return 0, false, nil
	}
	return *avg, true, nil
}

// ListOHLCVRange delegates to the data repository.
func (r *Repository) ListOHLCVRange(ctx context.Context, venueID uuid.UUID, symbol, timeframe string, from, to time.Time, limit int) ([]abi.Candle, error) {
	return r.ohlcv.QueryRange(ctx, venueID, symbol, timeframe, from, to, limit)
}

// ListOHLCVTimeframes returns the stored timeframes for (venue, symbol).
func (r *Repository) ListOHLCVTimeframes(ctx context.Context, venueID uuid.UUID, symbol string) ([]string, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT DISTINCT timeframe FROM ohlcv
		WHERE venue_id = $1 AND symbol = $2
		ORDER BY timeframe ASC`, venueID, symbol)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var tf string
		if err := rows.Scan(&tf); err != nil {
			return nil, err
		}
		out = append(out, tf)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ListBookSnapshotsRange returns recorded book snapshots in [from, to].
func (r *Repository) ListBookSnapshotsRange(ctx context.Context, venueID uuid.UUID, symbol string, from, to time.Time, limit int) ([]*data.BookSnapshotRecord, error) {
	return r.ohlcv.ListBookSnapshotsRange(ctx, venueID, symbol, from, to, limit)
}

// ListTapeRange returns recorded trade-tape ticks in [from, to].
func (r *Repository) ListTapeRange(ctx context.Context, venueID uuid.UUID, symbol string, from, to time.Time, limit int) ([]data.TapeTrade, error) {
	return r.ohlcv.ListTapeRange(ctx, venueID, symbol, from, to, limit)
}

// LatestFundingAt returns the latest funding observation at/before at.
func (r *Repository) LatestFundingAt(ctx context.Context, venueID, instrumentID uuid.UUID, at time.Time) (*data.FundingSnapshot, error) {
	return r.ohlcv.LatestFundingAt(ctx, venueID, instrumentID, at)
}
