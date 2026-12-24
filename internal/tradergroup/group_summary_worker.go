package tradergroup

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/trader"
)

const (
	defaultSummaryQueueCapacity = 4096
	defaultSummaryConcurrency   = 2
	defaultSummaryRefreshEvery  = 10 * time.Minute
	defaultSummarySweepLimit    = 100
)

// GroupSummaryCounters exposes group-summary worker/read observability.
type GroupSummaryCounters struct {
	Queued     int64
	Refreshed  int64
	Failed     int64
	Dropped    int64
	StaleReads int64
}

type groupSummaryJob struct {
	groupID uuid.UUID
	period  string
}

type groupSummaryWorker struct {
	repo            *Repository
	now             func() time.Time
	mu              sync.Mutex
	queue           chan groupSummaryJob
	pending         map[groupSummaryJob]struct{}
	dirty           map[groupSummaryJob]struct{}
	maxConcurrency  int
	refreshInterval time.Duration
	sweepLimit      int

	queued     atomic.Int64
	refreshed  atomic.Int64
	failed     atomic.Int64
	dropped    atomic.Int64
	staleReads atomic.Int64
}

func newGroupSummaryWorker(repo *Repository) *groupSummaryWorker {
	return &groupSummaryWorker{
		repo:            repo,
		now:             time.Now,
		queue:           make(chan groupSummaryJob, defaultSummaryQueueCapacity),
		pending:         map[groupSummaryJob]struct{}{},
		dirty:           map[groupSummaryJob]struct{}{},
		maxConcurrency:  defaultSummaryConcurrency,
		refreshInterval: defaultSummaryRefreshEvery,
		sweepLimit:      defaultSummarySweepLimit,
	}
}

func (w *groupSummaryWorker) currentTime() time.Time {
	if w != nil && w.now != nil {
		return w.now().UTC()
	}
	return time.Now().UTC()
}

func (w *groupSummaryWorker) counters() GroupSummaryCounters {
	if w == nil {
		return GroupSummaryCounters{}
	}
	return GroupSummaryCounters{
		Queued:     w.queued.Load(),
		Refreshed:  w.refreshed.Load(),
		Failed:     w.failed.Load(),
		Dropped:    w.dropped.Load(),
		StaleReads: w.staleReads.Load(),
	}
}

func (w *groupSummaryWorker) recordStaleReads(n int64) {
	if w != nil && n > 0 {
		w.staleReads.Add(n)
	}
}

// enqueue schedules a summary refresh without blocking. Keys already queued or
// in flight coalesce; a full bounded queue drops and counts the new job.
func (w *groupSummaryWorker) enqueue(job groupSummaryJob) bool {
	if w == nil || w.queue == nil {
		return false
	}
	if job.groupID == uuid.Nil {
		return false
	}
	if job.period == "" {
		job.period = trader.Period30D
	}
	w.mu.Lock()
	if w.pending == nil {
		w.pending = map[groupSummaryJob]struct{}{}
	}
	if _, ok := w.pending[job]; ok {
		w.mu.Unlock()
		return false
	}
	select {
	case w.queue <- job:
		w.pending[job] = struct{}{}
		w.queued.Add(1)
		w.mu.Unlock()
		return true
	default:
		w.dropped.Add(1)
		w.mu.Unlock()
		return false
	}
}

// enqueueRequired schedules a refresh that must not be lost when the same
// (group_id, period) is already queued or in flight: the pending job is marked
// dirty so the worker runs it again after the current pass. A fresh job is
// queued normally (bounded queue drops still recover via List fallback/sweep,
// while the atomic invalidation already removed the stale summary).
func (w *groupSummaryWorker) enqueueRequired(job groupSummaryJob) bool {
	if w == nil || w.queue == nil {
		return false
	}
	if job.groupID == uuid.Nil {
		return false
	}
	if job.period == "" {
		job.period = trader.Period30D
	}
	w.mu.Lock()
	if w.pending == nil {
		w.pending = map[groupSummaryJob]struct{}{}
	}
	if w.dirty == nil {
		w.dirty = map[groupSummaryJob]struct{}{}
	}
	if _, ok := w.pending[job]; ok {
		w.dirty[job] = struct{}{}
		w.mu.Unlock()
		return true
	}
	select {
	case w.queue <- job:
		w.pending[job] = struct{}{}
		w.queued.Add(1)
		w.mu.Unlock()
		return true
	default:
		w.dropped.Add(1)
		w.mu.Unlock()
		return false
	}
}

func (w *groupSummaryWorker) clearPending(job groupSummaryJob) {
	w.mu.Lock()
	delete(w.pending, job)
	delete(w.dirty, job)
	w.mu.Unlock()
}

// Start launches the bounded worker pool plus the periodic 30D sweep and
// blocks until ctx is canceled and all workers have stopped.
func (w *groupSummaryWorker) Start(ctx context.Context) {
	if w == nil {
		return
	}
	workers := w.maxConcurrency
	if workers <= 0 {
		workers = defaultSummaryConcurrency
	}
	if workers > defaultSummaryConcurrency {
		workers = defaultSummaryConcurrency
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

func (w *groupSummaryWorker) workerLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-w.queue:
			const maxPublishRetries = 5
			attempts := 0
			for {
				err := w.processJob(ctx, job)
				attempts++
				w.mu.Lock()
				_, dirty := w.dirty[job]
				if dirty {
					delete(w.dirty, job)
				}
				retry := ctx.Err() == nil && (dirty ||
					(errors.Is(err, errSummaryVersionChanged) && attempts < maxPublishRetries))
				if !retry {
					delete(w.pending, job)
					w.mu.Unlock()
					break
				}
				w.mu.Unlock()
			}
		}
	}
}

func (w *groupSummaryWorker) tickerLoop(ctx context.Context) {
	every := w.refreshInterval
	if every <= 0 {
		every = defaultSummaryRefreshEvery
	}
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_, _ = w.sweep(ctx)
		}
	}
}

func (w *groupSummaryWorker) processJob(ctx context.Context, job groupSummaryJob) error {
	if w == nil || w.repo == nil {
		return context.Canceled
	}
	err := w.repo.refreshGroupSummary(ctx, job.groupID, job.period, w.currentTime())
	if err != nil {
		if errors.Is(err, errSummaryVersionChanged) {
			return err
		}
		if ctx.Err() == nil {
			w.failed.Add(1)
		}
		return err
	}
	w.refreshed.Add(1)
	return nil
}

// sweep selects up to 100 groups that have members (oldest 30D summary first,
// missing summaries first) and enqueues non-blocking 30D refreshes.
func (w *groupSummaryWorker) sweep(ctx context.Context) (int, error) {
	if w == nil || w.repo == nil || w.repo.pool == nil {
		return 0, context.Canceled
	}
	limit := w.sweepLimit
	if limit <= 0 || limit > defaultSummarySweepLimit {
		limit = defaultSummarySweepLimit
	}
	rows, err := w.repo.pool.Query(ctx, `
		SELECT g.id
		FROM trader_groups g
		LEFT JOIN trader_group_summaries s
		  ON s.group_id = g.id AND s.period = '30D'
		WHERE EXISTS (
			SELECT 1 FROM trader_group_members m WHERE m.group_id = g.id
		)
		ORDER BY s.computed_at ASC NULLS FIRST, g.id
		LIMIT $1`, limit)
	if err != nil {
		return 0, err
	}
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, id := range ids {
		w.enqueue(groupSummaryJob{groupID: id, period: trader.Period30D})
	}
	return len(ids), nil
}

// StartGroupSummaryWorker runs the group-summary refresh worker until ctx is
// canceled.
func (r *Repository) StartGroupSummaryWorker(ctx context.Context) {
	if r.summaryWorker != nil {
		r.summaryWorker.Start(ctx)
	}
}

// GroupSummaryCounters returns worker/list group-summary counters.
func (r *Repository) GroupSummaryCounters() GroupSummaryCounters {
	return r.summaryWorker.counters()
}
