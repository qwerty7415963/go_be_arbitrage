package hyperliquid

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

type fakeBudgetClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeBudgetClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeBudgetClock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

var errBudgetBurstStop = errors.New("burst stop")

// TestBudget_StrictRollingWindow: a full minute of admissions blocks further
// weight until the oldest admission leaves the half-open 60s window (H2).
func TestBudget_StrictRollingWindow(t *testing.T) {
	clock := &fakeBudgetClock{t: time.Unix(1_700_000_000, 0)}
	b := NewBudget(60, 0)
	b.nowFn = clock.now

	for i := 0; i < 60; i++ {
		if err := b.Acquire(context.Background(), 1, PriorityBackground); err != nil {
			t.Fatalf("admit %d: %v", i, err)
		}
	}
	short, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := b.Acquire(short, 1, PriorityBackground); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("61st weight within the window must block, got %v", err)
	}

	clock.advance(59 * time.Second)
	short2, cancel2 := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel2()
	if err := b.Acquire(short2, 1, PriorityBackground); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("59s is still inside the rolling window, got %v", err)
	}

	clock.advance(time.Second)
	if err := b.Acquire(context.Background(), 1, PriorityBackground); err != nil {
		t.Fatalf("after 60s the window must free one slot: %v", err)
	}
}

// TestBudget_BurstAdmitsAtMostBudget: firing far more than the configured
// weight in one instant admits exactly budget (shared + reserve), and the
// reserve stays isolated from background traffic.
func TestBudget_BurstAdmitsAtMostBudget(t *testing.T) {
	clock := &fakeBudgetClock{t: time.Unix(1_700_000_000, 0)}
	b := NewBudget(100, 40) // shared 60, reserve 40
	b.nowFn = clock.now
	b.sleepFn = func(context.Context, time.Duration) error { return errBudgetBurstStop }

	background := 0
	for i := 0; i < 500; i++ {
		if err := b.Acquire(context.Background(), 1, PriorityBackground); err != nil {
			break
		}
		background++
	}
	if background != 60 {
		t.Fatalf("background burst admitted %d, want shared cap 60", background)
	}
	interactive := 0
	for i := 0; i < 500; i++ {
		if err := b.Acquire(context.Background(), 1, PriorityInteractive); err != nil {
			break
		}
		interactive++
	}
	if interactive != 40 {
		t.Fatalf("interactive burst admitted %d, want reserve cap 40", interactive)
	}
	if background+interactive != 100 {
		t.Fatalf("burst admitted %d weight, budget 100", background+interactive)
	}
	b.mu.Lock()
	sharedUsed := admissionWeight(b.shared)
	reserveUsed := admissionWeight(b.reserve)
	b.mu.Unlock()
	if sharedUsed != 60 || reserveUsed != 40 {
		t.Fatalf("window accounting shared=%v reserve=%v", sharedUsed, reserveUsed)
	}

	// A new 60s window admits another full budget.
	clock.advance(60 * time.Second)
	for i := 0; i < 60; i++ {
		if err := b.Acquire(context.Background(), 1, PriorityBackground); err != nil {
			t.Fatalf("next window admit %d: %v", i, err)
		}
	}
}

// TestBudget_ReserveIsolation: background cannot touch the interactive
// reserve, and interactive drains reserve before shared.
func TestBudget_ReserveIsolation(t *testing.T) {
	clock := &fakeBudgetClock{t: time.Unix(1_700_000_000, 0)}
	b := NewBudget(120, 60) // shared 60, reserve 60
	b.nowFn = clock.now
	b.sleepFn = func(context.Context, time.Duration) error { return errBudgetBurstStop }

	for i := 0; i < 60; i++ {
		if err := b.Acquire(context.Background(), 1, PriorityBackground); err != nil {
			t.Fatalf("background admit %d: %v", i, err)
		}
	}
	if err := b.Acquire(context.Background(), 1, PriorityBackground); err == nil {
		t.Fatal("background must not spill into the interactive reserve")
	}
	if err := b.Acquire(context.Background(), 1, PriorityInteractive); err != nil {
		t.Fatalf("interactive reserve admit: %v", err)
	}
	b.mu.Lock()
	sharedUsed := admissionWeight(b.shared)
	reserveUsed := admissionWeight(b.reserve)
	b.mu.Unlock()
	if sharedUsed != 60 || reserveUsed != 1 {
		t.Fatalf("interactive must drain reserve first: shared=%v reserve=%v", sharedUsed, reserveUsed)
	}
}

// TestBudget_GlobalPause stretches every acquire by the Retry-After pause.
func TestBudget_GlobalPause(t *testing.T) {
	clock := &fakeBudgetClock{t: time.Unix(1_700_000_000, 0)}
	b := NewBudget(600, 300)
	b.nowFn = clock.now
	var waits []time.Duration
	b.sleepFn = func(ctx context.Context, d time.Duration) error {
		waits = append(waits, d)
		clock.advance(d)
		return nil
	}
	b.Report429(5 * time.Second)
	if got := b.PausedUntil(); !got.Equal(clock.t.Add(5 * time.Second)) {
		t.Fatalf("paused until = %v, want %v", got, clock.t.Add(5*time.Second))
	}
	if err := b.Acquire(context.Background(), 2, PriorityBackground); err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if len(waits) == 0 || waits[0] < 5*time.Second {
		t.Fatalf("first wait must respect the 5s pause, got %v", waits)
	}
}

// TestParseRetryAfter covers delta-seconds, HTTP-date and invalid inputs.
func TestParseRetryAfter(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	if got := ParseRetryAfter("5", now); got != 5*time.Second {
		t.Fatalf("seconds: %v", got)
	}
	date := now.Add(10 * time.Second).Format(http.TimeFormat)
	if got := ParseRetryAfter(date, now); got != 10*time.Second {
		t.Fatalf("http-date: %v", got)
	}
	if got := ParseRetryAfter("nonsense", now); got != 0 {
		t.Fatalf("invalid: %v", got)
	}
	if got := ParseRetryAfter("-3", now); got != 0 {
		t.Fatalf("negative: %v", got)
	}
	if got := ParseRetryAfter("", now); got != 0 {
		t.Fatalf("empty: %v", got)
	}
}

// TestClient_429RetryAfterPausesBudget verifies the response hook parses
// Retry-After and applies the global pause; without a budget the client keeps
// the legacy behavior (no pause).
func TestClient_429RetryAfterPausesBudget(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "3")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":"rate limited"}`))
	}))
	defer srv.Close()

	b := NewBudget(900, 300)
	c := NewClient(srv.URL, 2*time.Second, 0).WithBudget(b)
	if _, err := c.FetchPortfolio(context.Background(), "0xabc"); err == nil {
		t.Fatal("want 429 error")
	}
	if got := b.PausedUntil(); got.Before(time.Now().Add(2 * time.Second)) {
		t.Fatalf("global pause not applied: %v", got)
	}
	if got := c.lastRetryAfter(); got < 2*time.Second {
		t.Fatalf("retry-after not recorded: %v", got)
	}

	off := NewClient(srv.URL, 2*time.Second, 0)
	if _, err := off.FetchPortfolio(context.Background(), "0xabc"); err == nil {
		t.Fatal("want 429 error without budget")
	}
	if off.budget != nil {
		t.Fatal("enforce-off client must not have a budget")
	}
}

// TestBudget_ZeroSharedFailsFast (R3): reserve == total must make background
// reject immediately instead of sleeping for budgetMaxWait.
func TestBudget_ZeroSharedFailsFast(t *testing.T) {
	b := NewBudget(60, 60) // all weight reserved for interactive
	start := time.Now()
	err := b.Acquire(context.Background(), 1, PriorityBackground)
	if !errors.Is(err, ErrBudgetWeightExceedsCap) {
		t.Fatalf("want ErrBudgetWeightExceedsCap, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 50*time.Millisecond {
		t.Fatalf("background must fail fast, took %v", elapsed)
	}
	// Interactive still has the full reserve.
	if err := b.Acquire(context.Background(), 1, PriorityInteractive); err != nil {
		t.Fatalf("interactive acquire: %v", err)
	}
	// Weight beyond even the combined cap fails fast for both classes.
	b2 := NewBudget(60, 30)
	if err := b2.Acquire(context.Background(), 61, PriorityInteractive); !errors.Is(err, ErrBudgetWeightExceedsCap) {
		t.Fatalf("oversized interactive weight: %v", err)
	}
}
