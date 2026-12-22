package tradergroup

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/qwerty7415963/go_be_arbitrage/internal/trader"
)

const (
	defaultCashflowQueueCapacity = 4096
	defaultCashflowConcurrency   = 4
	defaultRepairInterval        = 15 * time.Minute
	defaultCleanupInterval       = 24 * time.Hour
	defaultCleanupBatch          = 1000
)

type cashflowWorker struct {
	pool            *pgxpool.Pool
	fetch           CashflowFetcher
	now             func() time.Time
	mu              sync.Mutex
	queue           chan walletKey
	pending         map[walletKey]struct{}
	maxConcurrency  int
	repairInterval  time.Duration
	cleanupInterval time.Duration
	repairLimit     int
	cleanupBatch    int

	queued     atomic.Int64
	refreshed  atomic.Int64
	failed     atomic.Int64
	dropped    atomic.Int64
	staleReads atomic.Int64
}

func newCashflowWorker(pool *pgxpool.Pool, fetch CashflowFetcher) *cashflowWorker {
	return &cashflowWorker{
		pool:            pool,
		fetch:           fetch,
		now:             time.Now,
		queue:           make(chan walletKey, defaultCashflowQueueCapacity),
		pending:         map[walletKey]struct{}{},
		maxConcurrency:  defaultCashflowConcurrency,
		repairInterval:  defaultRepairInterval,
		cleanupInterval: defaultCleanupInterval,
		repairLimit:     cashflowRepairBatch,
		cleanupBatch:    defaultCleanupBatch,
	}
}

func (w *cashflowWorker) setFetcher(fn CashflowFetcher) {
	if w == nil {
		return
	}
	w.fetch = fn
}

func (w *cashflowWorker) currentTime() time.Time {
	if w != nil && w.now != nil {
		return w.now().UTC()
	}
	return time.Now().UTC()
}

func (w *cashflowWorker) counters() CashflowCounters {
	if w == nil {
		return CashflowCounters{}
	}
	return CashflowCounters{
		Queued:     w.queued.Load(),
		Refreshed:  w.refreshed.Load(),
		Failed:     w.failed.Load(),
		Dropped:    w.dropped.Load(),
		StaleReads: w.staleReads.Load(),
	}
}

func (w *cashflowWorker) recordStaleReads(n int64) {
	if w != nil && n > 0 {
		w.staleReads.Add(n)
	}
}

// enqueue schedules a wallet refresh without blocking. Keys already queued or
// in flight coalesce to one job; when the bounded queue is full the new job is
// dropped and counted (the repair sweep can recover it later).
func (w *cashflowWorker) enqueue(k walletKey) bool {
	if w == nil || w.queue == nil {
		return false
	}
	key := normalizeWalletKey(k.venueID, k.addr)
	if key.venueID == uuid.Nil || key.addr == "" {
		return false
	}
	w.mu.Lock()
	if w.pending == nil {
		w.pending = map[walletKey]struct{}{}
	}
	if _, ok := w.pending[key]; ok {
		w.mu.Unlock()
		return false
	}
	select {
	case w.queue <- key:
		w.pending[key] = struct{}{}
		w.queued.Add(1)
		w.mu.Unlock()
		return true
	default:
		w.dropped.Add(1)
		w.mu.Unlock()
		return false
	}
}

func (w *cashflowWorker) clearPending(key walletKey) {
	w.mu.Lock()
	delete(w.pending, normalizeWalletKey(key.venueID, key.addr))
	w.mu.Unlock()
}

// Start launches the bounded worker pool plus repair/cleanup tickers and
// blocks until ctx is cancelled and all workers have stopped.
func (w *cashflowWorker) Start(ctx context.Context) {
	if w == nil {
		return
	}
	workers := w.maxConcurrency
	if workers <= 0 {
		workers = defaultCashflowConcurrency
	}
	if workers > defaultCashflowConcurrency {
		workers = defaultCashflowConcurrency
	}
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w.workerLoop(ctx)
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		w.tickerLoop(ctx)
	}()
	<-ctx.Done()
	wg.Wait()
}

func (w *cashflowWorker) workerLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case key := <-w.queue:
			_ = w.processJob(ctx, key)
			w.clearPending(key)
		}
	}
}

func (w *cashflowWorker) tickerLoop(ctx context.Context) {
	repairEvery := w.repairInterval
	if repairEvery <= 0 {
		repairEvery = defaultRepairInterval
	}
	cleanupEvery := w.cleanupInterval
	if cleanupEvery <= 0 {
		cleanupEvery = defaultCleanupInterval
	}
	repairTicker := time.NewTicker(repairEvery)
	defer repairTicker.Stop()
	cleanupTicker := time.NewTicker(cleanupEvery)
	defer cleanupTicker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-repairTicker.C:
			_, _ = w.repairSweep(ctx)
		case <-cleanupTicker.C:
			_, _ = w.cleanupOrphans(ctx)
		}
	}
}

// processJob refreshes one wallet: honour next_retry_at, fetch all 180-day
// transfer pages (cap 100), aggregate by UTC day, and replace persisted rows +
// state transactionally. Failures preserve existing rows/last_success and set
// a bounded exponential backoff.
func (w *cashflowWorker) processJob(ctx context.Context, key walletKey) error {
	if w == nil || w.pool == nil {
		return errors.New("cashflow worker database unavailable")
	}
	key = normalizeWalletKey(key.venueID, key.addr)
	now := w.currentTime()
	st, err := w.loadState(ctx, key)
	if err != nil {
		if ctx.Err() == nil {
			w.failed.Add(1)
		}
		return err
	}
	if st != nil && st.NextRetryAt != nil && now.Before(*st.NextRetryAt) {
		return nil
	}
	prevAttempts := 0
	if st != nil {
		prevAttempts = st.Attempts
	}
	code, err := w.venueCode(ctx, key.venueID)
	if err != nil {
		if ctx.Err() != nil {
			return err
		}
		return w.failJob(ctx, key, prevAttempts, now, err)
	}
	rows, err := fetchAllTransferPages(ctx, w.fetch, code, key.addr)
	if err != nil {
		if ctx.Err() != nil {
			return err
		}
		return w.failJob(ctx, key, prevAttempts, now, err)
	}
	days := aggregateCashflows(rows)
	if err := w.persistSuccess(ctx, key, days, now); err != nil {
		if ctx.Err() != nil {
			return err
		}
		return w.failJob(ctx, key, prevAttempts, now, err)
	}
	w.refreshed.Add(1)
	return nil
}

func fetchAllTransferPages(ctx context.Context, fetch CashflowFetcher, venueCode, addr string) ([]trader.TransferDTO, error) {
	if fetch == nil {
		return nil, errors.New("cashflow transfer fetcher not configured")
	}
	var all []trader.TransferDTO
	cursor := ""
	for page := 1; page <= cashflowMaxPages; page++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pg, err := fetch(ctx, venueCode, addr, cashflowLookbackDays, cashflowFetchLimit, cursor)
		if err != nil {
			return nil, err
		}
		if pg == nil {
			return nil, errors.New("cashflow transfer fetcher returned nil page")
		}
		all = append(all, pg.Rows...)
		if !pg.HasMore {
			return all, nil
		}
		if page == cashflowMaxPages {
			return nil, fmt.Errorf("cashflow transfer pagination exceeded %d pages", cashflowMaxPages)
		}
		if pg.NextCursor == "" {
			return nil, errors.New("cashflow transfer pagination missing next cursor")
		}
		cursor = pg.NextCursor
	}
	return nil, fmt.Errorf("cashflow transfer pagination exceeded %d pages", cashflowMaxPages)
}

func (w *cashflowWorker) loadState(ctx context.Context, key walletKey) (*walletCashflowState, error) {
	st := &walletCashflowState{}
	err := w.pool.QueryRow(ctx, `
		SELECT status, lookback_days, last_success_at, last_attempt_at,
		       attempts, next_retry_at, last_error
		FROM trader_wallet_cashflow_state
		WHERE venue_id = $1 AND wallet_address = $2`, key.venueID, key.addr).Scan(
		&st.Status, &st.LookbackDays, &st.LastSuccessAt, &st.LastAttemptAt,
		&st.Attempts, &st.NextRetryAt, &st.LastError)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return st, nil
}

func (w *cashflowWorker) venueCode(ctx context.Context, venueID uuid.UUID) (string, error) {
	var code string
	if err := w.pool.QueryRow(ctx, `SELECT code FROM venues WHERE id = $1`, venueID).Scan(&code); err != nil {
		return "", err
	}
	return code, nil
}

func cashflowBackoff(attempts int) time.Duration {
	switch {
	case attempts <= 1:
		return time.Minute
	case attempts == 2:
		return 5 * time.Minute
	case attempts == 3:
		return 15 * time.Minute
	default:
		return time.Hour
	}
}

func (w *cashflowWorker) failJob(ctx context.Context, key walletKey, prevAttempts int, now time.Time, cause error) error {
	w.failed.Add(1)
	msg := truncateCashflowError(cause)
	if err := w.recordFailure(ctx, key, prevAttempts, now, msg); err != nil && ctx.Err() == nil {
		// Best-effort error state write; still surface the original failure.
		_ = err
	}
	return cause
}

func (w *cashflowWorker) recordFailure(ctx context.Context, key walletKey, prevAttempts int, now time.Time, msg string) error {
	nextRetry := now.Add(cashflowBackoff(prevAttempts + 1))
	_, err := w.pool.Exec(ctx, `
		INSERT INTO trader_wallet_cashflow_state
			(venue_id, wallet_address, status, lookback_days, last_success_at,
			 last_attempt_at, attempts, next_retry_at, last_error, updated_at)
		VALUES ($1, $2, 'error', 0, NULL, $3, 1, $4, $5, $3)
		ON CONFLICT (venue_id, wallet_address) DO UPDATE SET
			status = 'error',
			last_attempt_at = EXCLUDED.last_attempt_at,
			attempts = trader_wallet_cashflow_state.attempts + 1,
			next_retry_at = EXCLUDED.next_retry_at,
			last_error = EXCLUDED.last_error,
			updated_at = EXCLUDED.updated_at`,
		key.venueID, key.addr, now, nextRetry, msg)
	return err
}

func (w *cashflowWorker) persistSuccess(ctx context.Context, key walletKey, days map[time.Time]float64, now time.Time) error {
	tx, err := w.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	windowStart := now.UTC().AddDate(0, 0, -cashflowLookbackDays).Truncate(24 * time.Hour)
	if _, err := tx.Exec(ctx, `
		DELETE FROM trader_wallet_daily_cashflow
		WHERE venue_id = $1 AND wallet_address = $2 AND stat_date >= $3::date`,
		key.venueID, key.addr, windowStart); err != nil {
		return err
	}

	normalized := make(map[time.Time]float64, len(days))
	for d, v := range days {
		normalized[d.UTC().Truncate(24*time.Hour)] += v
	}
	ordered := make([]time.Time, 0, len(normalized))
	for d := range normalized {
		ordered = append(ordered, d)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Before(ordered[j]) })
	for _, day := range ordered {
		cf := normalized[day]
		if _, err := tx.Exec(ctx, `
			INSERT INTO trader_wallet_daily_cashflow
				(venue_id, wallet_address, stat_date, cashflow, updated_at)
			VALUES ($1, $2, $3::date, $4, $5)
			ON CONFLICT (venue_id, wallet_address, stat_date) DO UPDATE SET
				cashflow = EXCLUDED.cashflow,
				updated_at = EXCLUDED.updated_at`,
			key.venueID, key.addr, day, cf, now); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM trader_wallet_daily_cashflow
		WHERE venue_id = $1 AND wallet_address = $2 AND stat_date < $3::date`,
		key.venueID, key.addr, windowStart); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO trader_wallet_cashflow_state
			(venue_id, wallet_address, status, lookback_days, last_success_at,
			 last_attempt_at, attempts, next_retry_at, last_error, updated_at)
		VALUES ($1, $2, 'ready', $3, $4, $4, 0, NULL, NULL, $4)
		ON CONFLICT (venue_id, wallet_address) DO UPDATE SET
			status = 'ready',
			lookback_days = EXCLUDED.lookback_days,
			last_success_at = EXCLUDED.last_success_at,
			last_attempt_at = EXCLUDED.last_attempt_at,
			attempts = 0,
			next_retry_at = NULL,
			last_error = NULL,
			updated_at = EXCLUDED.updated_at`,
		key.venueID, key.addr, cashflowLookbackDays, now); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// repairSweep selects up to 200 group-member wallets whose state is missing,
// error and due, or ready but stale (>1h), and enqueues non-blocking refreshes.
func (w *cashflowWorker) repairSweep(ctx context.Context) (int, error) {
	if w == nil || w.pool == nil {
		return 0, errors.New("cashflow worker database unavailable")
	}
	limit := w.repairLimit
	if limit <= 0 || limit > cashflowRepairBatch {
		limit = cashflowRepairBatch
	}
	now := w.currentTime()
	staleBefore := now.Add(-cashflowFreshness)
	rows, err := w.pool.Query(ctx, `
		SELECT m.venue_id, lower(trim(m.wallet_address))
		FROM (
			SELECT DISTINCT venue_id, lower(trim(wallet_address)) AS wallet_address
			FROM trader_group_members
		) m
		LEFT JOIN trader_wallet_cashflow_state s
			ON s.venue_id = m.venue_id AND s.wallet_address = m.wallet_address
		WHERE s.venue_id IS NULL
		   OR (s.status = 'error' AND (s.next_retry_at IS NULL OR s.next_retry_at <= $2))
		   OR (s.status = 'ready' AND (s.last_success_at IS NULL OR s.last_success_at < $1))
		ORDER BY m.venue_id, m.wallet_address
		LIMIT $3`, staleBefore, now, limit)
	if err != nil {
		return 0, err
	}
	var keys []walletKey
	for rows.Next() {
		var vid uuid.UUID
		var addr string
		if err := rows.Scan(&vid, &addr); err != nil {
			rows.Close()
			return 0, err
		}
		keys = append(keys, normalizeWalletKey(vid, addr))
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, k := range keys {
		w.enqueue(k)
	}
	return len(keys), nil
}

// cleanupOrphans deletes state + daily rows for up to cleanupBatch keys no
// longer referenced by any trader_group_members row.
func (w *cashflowWorker) cleanupOrphans(ctx context.Context) (int, error) {
	if w == nil || w.pool == nil {
		return 0, errors.New("cashflow worker database unavailable")
	}
	limit := w.cleanupBatch
	if limit <= 0 {
		limit = defaultCleanupBatch
	}
	rows, err := w.pool.Query(ctx, `
		SELECT k.venue_id, k.wallet_address
		FROM (
			SELECT venue_id, wallet_address FROM trader_wallet_cashflow_state
			UNION
			SELECT DISTINCT venue_id, wallet_address FROM trader_wallet_daily_cashflow
		) k
		WHERE NOT EXISTS (
			SELECT 1 FROM trader_group_members m
			WHERE m.venue_id = k.venue_id AND lower(trim(m.wallet_address)) = k.wallet_address
		)
		ORDER BY k.venue_id, k.wallet_address
		LIMIT $1`, limit)
	if err != nil {
		return 0, err
	}
	var keys []walletKey
	for rows.Next() {
		var vid uuid.UUID
		var addr string
		if err := rows.Scan(&vid, &addr); err != nil {
			rows.Close()
			return 0, err
		}
		keys = append(keys, normalizeWalletKey(vid, addr))
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if len(keys) == 0 {
		return 0, nil
	}
	vids, addrs := splitKeys(keys)
	tx, err := w.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `
		DELETE FROM trader_wallet_daily_cashflow
		WHERE (venue_id, wallet_address) IN (SELECT unnest($1::uuid[]), unnest($2::text[]))`,
		vids, addrs); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM trader_wallet_cashflow_state
		WHERE (venue_id, wallet_address) IN (SELECT unnest($1::uuid[]), unnest($2::text[]))`,
		vids, addrs); err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return len(keys), nil
}
