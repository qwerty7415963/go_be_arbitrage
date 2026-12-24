package tradergroup

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/trader"
)

func f64(v float64) *float64 { return &v }
func bptr(v bool) *bool      { return &v }

func TestAggregateCashflows_FormulaAndUTCBucketing(t *testing.T) {
	day := time.Date(2026, 12, 20, 15, 30, 0, 0, time.FixedZone("x", 2*3600))
	utcDay := day.UTC().Truncate(24 * time.Hour)
	nextDay := utcDay.Add(24 * time.Hour)

	rows := []trader.TransferDTO{
		// UsdcValue preferred over Amount; deposit positive.
		{Time: day, UsdcValue: f64(100), Amount: f64(90), IsDeposit: bptr(true), Type: "deposit"},
		// Withdraw (IsDeposit=false) negative, falls back to Amount.
		{Time: day, Amount: f64(40), IsDeposit: bptr(false), Type: "withdraw"},
		// IsDeposit nil + withdraw type negative.
		{Time: day, UsdcValue: f64(25), IsDeposit: nil, Type: "withdraw"},
		// IsDeposit nil + other type keeps positive amount.
		{Time: day, UsdcValue: f64(10), IsDeposit: nil, Type: "internalTransfer"},
		// Both values missing -> 0.
		{Time: day, IsDeposit: bptr(true), Type: "deposit"},
		// Next UTC day separate bucket.
		{Time: nextDay.Add(time.Hour), UsdcValue: f64(7), IsDeposit: bptr(true)},
	}
	got := aggregateCashflows(rows)
	if len(got) != 2 {
		t.Fatalf("days=%d want 2: %v", len(got), got)
	}
	// 100 - 40 - 25 + 10 = 45
	if got[utcDay] != 45 {
		t.Errorf("day1=%v want 45", got[utcDay])
	}
	if got[nextDay] != 7 {
		t.Errorf("day2=%v want 7", got[nextDay])
	}
	if empty := aggregateCashflows(nil); len(empty) != 0 {
		t.Errorf("nil rows must yield empty map, got %v", empty)
	}
}

func TestCashflowStateValid_FreshnessAndLookback(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	fresh := now.Add(-time.Hour) // boundary equality is valid
	stale := now.Add(-time.Hour - time.Nanosecond)
	ready := &walletCashflowState{Status: "ready", LookbackDays: 30, LastSuccessAt: &fresh}

	if !cashflowStateValid(ready, now, 30) {
		t.Error("ready + exactly 1h + lookback>=required must be valid")
	}
	if !cashflowStateValid(ready, now, 1) {
		t.Error("required 1D must be valid")
	}
	if cashflowStateValid(ready, now, 90) {
		t.Error("insufficient lookback must be invalid")
	}
	if cashflowStateValid(&walletCashflowState{Status: "ready", LookbackDays: 30, LastSuccessAt: &stale}, now, 30) {
		t.Error("stale (>1h) must be invalid")
	}
	if cashflowStateValid(&walletCashflowState{Status: "error", LookbackDays: 30, LastSuccessAt: &fresh}, now, 30) {
		t.Error("error status must be invalid")
	}
	if cashflowStateValid(nil, now, 30) {
		t.Error("missing state must be invalid")
	}
	if cashflowStateValid(&walletCashflowState{Status: "ready", LookbackDays: 30}, now, 30) {
		t.Error("nil last_success_at must be invalid")
	}
	if cashflowStateValid(ready, now, 0) {
		t.Error("requiredDays 0 (ALL) must never be valid")
	}
	// Future timestamp within tolerance remains fresh.
	future := now.Add(time.Minute)
	if !cashflowStateValid(&walletCashflowState{Status: "ready", LookbackDays: 180, LastSuccessAt: &future}, now, 90) {
		t.Error("future last_success_at should be treated as fresh")
	}
}

func TestRequiredLookbackDays(t *testing.T) {
	cases := map[string]int{
		trader.Period1D:  1,
		trader.Period7D:  7,
		trader.Period30D: 30,
		"90D":            90,
		trader.PeriodALL: 0,
		"bad":            0,
	}
	for period, want := range cases {
		if got := requiredLookbackDays(period); got != want {
			t.Errorf("requiredLookbackDays(%q)=%d want %d", period, got, want)
		}
	}
}

func TestNormalizeWalletKeyAndTruncateError(t *testing.T) {
	vid := uuid.New()
	k := normalizeWalletKey(vid, "  0xAbC  ")
	if k.venueID != vid || k.addr != "0xabc" {
		t.Errorf("normalized key=%+v", k)
	}
	long := errors.New(strings.Repeat("x", maxCashflowErrorLen+50))
	if got := truncateCashflowError(long); len(got) != maxCashflowErrorLen {
		t.Errorf("truncated len=%d want %d", len(got), maxCashflowErrorLen)
	}
	if truncateCashflowError(nil) != "" {
		t.Error("nil error must yield empty message")
	}
}

func TestCashflowBackoff(t *testing.T) {
	cases := map[int]time.Duration{
		0:  time.Minute,
		1:  time.Minute,
		2:  5 * time.Minute,
		3:  15 * time.Minute,
		4:  time.Hour,
		99: time.Hour,
	}
	for attempts, want := range cases {
		if got := cashflowBackoff(attempts); got != want {
			t.Errorf("backoff(%d)=%s want %s", attempts, got, want)
		}
	}
}

func TestFetchAllTransferPages_Pagination(t *testing.T) {
	var cursors []string
	calls := 0
	fetch := func(ctx context.Context, venueCode, addr string, days, limit int, cursor string) (*trader.TransfersPage, error) {
		calls++
		cursors = append(cursors, cursor)
		if venueCode != "hl" || addr != "0xabc" || days != 180 || limit != 500 {
			t.Errorf("unexpected args venue=%s addr=%s days=%d limit=%d", venueCode, addr, days, limit)
		}
		switch cursor {
		case "":
			return &trader.TransfersPage{
				Rows:       []trader.TransferDTO{{Hash: "a"}, {Hash: "b"}},
				HasMore:    true,
				NextCursor: "c1",
			}, nil
		case "c1":
			return &trader.TransfersPage{
				Rows:       []trader.TransferDTO{{Hash: "c"}},
				HasMore:    true,
				NextCursor: "c2",
			}, nil
		case "c2":
			return &trader.TransfersPage{
				Rows:    []trader.TransferDTO{{Hash: "d"}},
				HasMore: false,
			}, nil
		default:
			t.Fatalf("unexpected cursor %q", cursor)
			return nil, nil
		}
	}
	rows, err := fetchAllTransferPages(context.Background(), fetch, "hl", "0xabc")
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(rows) != 4 {
		t.Errorf("rows=%d want 4", len(rows))
	}
	if calls != 3 {
		t.Errorf("calls=%d want 3", calls)
	}
	wantCursors := []string{"", "c1", "c2"}
	for i, want := range wantCursors {
		if cursors[i] != want {
			t.Errorf("cursor[%d]=%q want %q", i, cursors[i], want)
		}
	}
}

func TestFetchAllTransferPages_PageCapFailsWithoutPartial(t *testing.T) {
	calls := 0
	fetch := func(ctx context.Context, venueCode, addr string, days, limit int, cursor string) (*trader.TransfersPage, error) {
		calls++
		return &trader.TransfersPage{
			Rows:       []trader.TransferDTO{{Hash: "row"}},
			HasMore:    true,
			NextCursor: "next",
		}, nil
	}
	rows, err := fetchAllTransferPages(context.Background(), fetch, "hl", "0xabc")
	if err == nil {
		t.Fatal("expected pagination cap error")
	}
	if rows != nil {
		t.Errorf("must not return partial rows, got %d", len(rows))
	}
	if calls != cashflowMaxPages {
		t.Errorf("calls=%d want %d", calls, cashflowMaxPages)
	}
}

func TestFetchAllTransferPages_EdgeErrors(t *testing.T) {
	if _, err := fetchAllTransferPages(context.Background(), nil, "hl", "0xabc"); err == nil {
		t.Error("nil fetcher must error")
	}
	if _, err := fetchAllTransferPages(context.Background(), func(context.Context, string, string, int, int, string) (*trader.TransfersPage, error) {
		return nil, nil
	}, "hl", "0xabc"); err == nil {
		t.Error("nil page must error")
	}
	if _, err := fetchAllTransferPages(context.Background(), func(context.Context, string, string, int, int, string) (*trader.TransfersPage, error) {
		return &trader.TransfersPage{HasMore: true}, nil
	}, "hl", "0xabc"); err == nil {
		t.Error("has_more without next_cursor must error")
	}
	want := errors.New("boom")
	if _, err := fetchAllTransferPages(context.Background(), func(context.Context, string, string, int, int, string) (*trader.TransfersPage, error) {
		return nil, want
	}, "hl", "0xabc"); !errors.Is(err, want) {
		t.Errorf("fetch error not propagated: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := fetchAllTransferPages(ctx, func(ctx context.Context, _, _ string, _, _ int, _ string) (*trader.TransfersPage, error) {
		return nil, ctx.Err()
	}, "hl", "0xabc"); !errors.Is(err, context.Canceled) {
		t.Errorf("context cancellation not propagated: %v", err)
	}
}

func TestCashflowWorker_QueueCoalesceNonBlockingDrop(t *testing.T) {
	w := newCashflowWorker(nil, nil)
	w.queue = make(chan walletKey, 1)
	vid := uuid.New()
	k1 := walletKey{venueID: vid, addr: " 0xAAA "}
	k2 := walletKey{venueID: vid, addr: "0xbbb"}

	if !w.enqueue(k1) {
		t.Fatal("first enqueue must be accepted")
	}
	if w.enqueue(walletKey{venueID: vid, addr: "0xaaa"}) {
		t.Error("duplicate while queued must coalesce to false")
	}
	if w.enqueue(k2) {
		t.Error("full queue must drop new job")
	}
	c := w.counters()
	if c.Queued != 1 || c.Dropped != 1 {
		t.Errorf("queued=%d dropped=%d want 1/1", c.Queued, c.Dropped)
	}
	// Drain the queued key as the worker loop would and clear pending.
	got := <-w.queue
	if got.addr != "0xaaa" {
		t.Errorf("queued key addr=%q want normalized 0xaaa", got.addr)
	}
	w.mu.Lock()
	delete(w.pending, got)
	w.mu.Unlock()
	if !w.enqueue(k2) {
		t.Error("enqueue after drain must succeed")
	}
	if c := w.counters(); c.Queued != 2 {
		t.Errorf("queued=%d want 2", c.Queued)
	}
	w.recordStaleReads(3)
	if c := w.counters(); c.StaleReads != 3 {
		t.Errorf("stale_reads=%d want 3", c.StaleReads)
	}
}

func TestCashflowWorker_StartStopsOnContextCancel(t *testing.T) {
	w := newCashflowWorker(nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		w.Start(ctx)
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not stop on context cancellation")
	}
}
