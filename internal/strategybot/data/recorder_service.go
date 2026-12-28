package data

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/orderbook"
)

// SnapshotSubscriber is the live order-book stream seam (implemented by
// *orderbook.Service; tests inject a fake channel source).
type SnapshotSubscriber interface {
	Subscribe(venueID, instrumentID uuid.UUID) chan *orderbook.OrderBookSnapshot
	Unsubscribe(venueID, instrumentID uuid.UUID, ch chan *orderbook.OrderBookSnapshot)
}

// RecorderSubscription describes one symbol subscription for the background
// order-flow recorder service.
type RecorderSubscription struct {
	VenueID      uuid.UUID
	InstrumentID uuid.UUID
	Symbol       string
	Depth        int
	Interval     time.Duration
}

type recorderWorker struct {
	sub      RecorderSubscription
	recorder *OrderFlowRecorder
	ch       chan *orderbook.OrderBookSnapshot
}

// RecorderService is the P3 background order-flow recorder: it subscribes to
// orderbook snapshot streams and persists top-N ob_snapshots through
// OrderFlowRecorder, plus trade_tape rows and retention cleanup (contract v1.3
// §5.4/§6).
type RecorderService struct {
	store      OrderFlowStore
	subscriber SnapshotSubscriber

	mu      sync.Mutex
	running bool
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	workers map[string]*recorderWorker
}

// NewRecorderService creates a startable/stoppable recorder service.
func NewRecorderService(store OrderFlowStore, subscriber SnapshotSubscriber) (*RecorderService, error) {
	if store == nil {
		return nil, errors.New("data: recorder service requires a store")
	}
	return &RecorderService{
		store:      store,
		subscriber: subscriber,
		workers:    map[string]*recorderWorker{},
	}, nil
}

func subKey(sub RecorderSubscription) string {
	return sub.VenueID.String() + "/" + sub.InstrumentID.String()
}

// AddSubscription registers a symbol stream. If the service is already
// running, the worker starts immediately.
func (s *RecorderService) AddSubscription(sub RecorderSubscription) error {
	rec, err := NewOrderFlowRecorder(RecorderConfig{
		VenueID: sub.VenueID, Symbol: sub.Symbol, Depth: sub.Depth, Interval: sub.Interval, Store: s.store,
	})
	if err != nil {
		return err
	}
	key := subKey(sub)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.workers[key]; exists {
		return fmt.Errorf("data: recorder subscription already exists for %s", key)
	}
	w := &recorderWorker{sub: sub, recorder: rec}
	s.workers[key] = w
	if s.running {
		s.startWorkerLocked(w)
	}
	return nil
}

// Start begins consuming snapshot streams for all registered subscriptions.
func (s *RecorderService) Start(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.ctx, s.cancel = context.WithCancel(ctx)
	s.running = true
	for _, w := range s.workers {
		s.startWorkerLocked(w)
	}
	return nil
}

func (s *RecorderService) startWorkerLocked(w *recorderWorker) {
	if s.subscriber == nil {
		return
	}
	ch := s.subscriber.Subscribe(w.sub.VenueID, w.sub.InstrumentID)
	w.ch = ch
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.runWorker(s.ctx, w, ch)
	}()
}

func (s *RecorderService) runWorker(ctx context.Context, w *recorderWorker, ch chan *orderbook.OrderBookSnapshot) {
	for {
		select {
		case <-ctx.Done():
			return
		case snap, ok := <-ch:
			if !ok {
				return
			}
			if snap == nil {
				continue
			}
			bids, err := snapshotLevels(snap.Bids, w.recorder.cfg.Depth)
			if err != nil {
				continue
			}
			asks, err := snapshotLevels(snap.Asks, w.recorder.cfg.Depth)
			if err != nil {
				continue
			}
			ts := snap.Timestamp
			if ts.IsZero() {
				ts = w.recorder.cfg.Now()
			}
			_, _ = w.recorder.RecordSnapshot(ctx, ts, bids, asks)
		}
	}
}

func snapshotLevels(levels []orderbook.PriceLevel, depth int) ([]BookLevel, error) {
	out := make([]BookLevel, 0, depth)
	for i := 0; i < len(levels) && len(out) < depth; i++ {
		price, err := parsePositiveFloat(levels[i].Price)
		if err != nil {
			return nil, err
		}
		qty, err := parsePositiveFloatAllowZero(levels[i].Quantity)
		if err != nil {
			return nil, err
		}
		out = append(out, BookLevel{Price: price, Qty: qty})
	}
	return out, nil
}

func parsePositiveFloat(raw string) (float64, error) {
	v, err := parseNonNegativeFloat(raw)
	if err != nil {
		return 0, err
	}
	if v <= 0 {
		return 0, fmt.Errorf("data: price must be > 0: %q", raw)
	}
	return v, nil
}

func parsePositiveFloatAllowZero(raw string) (float64, error) {
	return parseNonNegativeFloat(raw)
}

func parseNonNegativeFloat(raw string) (float64, error) {
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil {
		return 0, err
	}
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0, fmt.Errorf("data: invalid number %q", raw)
	}
	return v, nil
}

// Stop cancels all workers, unsubscribes streams and waits for them to exit.
func (s *RecorderService) Stop() {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return
	}
	s.running = false
	cancel := s.cancel
	workers := make([]*recorderWorker, 0, len(s.workers))
	for _, w := range s.workers {
		workers = append(workers, w)
	}
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if s.subscriber != nil {
		for _, w := range workers {
			if w.ch != nil {
				s.subscriber.Unsubscribe(w.sub.VenueID, w.sub.InstrumentID, w.ch)
			}
		}
	}
	s.wg.Wait()
}

// RecordTrades validates/normalizes trade-tape rows and persists them.
func (s *RecorderService) RecordTrades(ctx context.Context, trades []TapeTrade) (int, error) {
	return normalizeAndStoreTrades(ctx, s.store, trades)
}

func normalizeAndStoreTrades(ctx context.Context, store OrderFlowStore, trades []TapeTrade) (int, error) {
	if store == nil {
		return 0, errors.New("data: trade store is required")
	}
	if len(trades) == 0 {
		return 0, nil
	}
	rows := make([]TapeTrade, 0, len(trades))
	for i, tr := range trades {
		side := strings.ToLower(strings.TrimSpace(tr.Side))
		if side != "buy" && side != "sell" {
			return 0, fmt.Errorf("data: trade %d invalid side %q", i, tr.Side)
		}
		tr.Side = side
		if math.IsNaN(tr.Price) || math.IsInf(tr.Price, 0) || tr.Price <= 0 ||
			math.IsNaN(tr.Qty) || math.IsInf(tr.Qty, 0) || tr.Qty <= 0 || tr.TS.IsZero() {
			return 0, fmt.Errorf("data: trade %d invalid price/qty/ts", i)
		}
		tr.TS = tr.TS.UTC()
		if tr.VenueID == uuid.Nil || tr.Symbol == "" {
			return 0, fmt.Errorf("data: trade %d missing venue/symbol", i)
		}
		rows = append(rows, tr)
	}
	return store.UpsertTape(ctx, rows)
}

// RunRetention trims old order-flow rows through the service store.
func (s *RecorderService) RunRetention(ctx context.Context, now time.Time, maxAge time.Duration) (int64, int64, error) {
	return RunRetention(ctx, s.store, now, maxAge)
}

// SubscriptionCount reports the number of registered subscriptions.
func (s *RecorderService) SubscriptionCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.workers)
}
