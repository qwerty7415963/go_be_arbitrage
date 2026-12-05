package hyperliquid

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ErrBudgetWeightExceedsCap is returned immediately (not after a long sleep)
// when a request's weight can never fit the caller's bucket (R3).
var ErrBudgetWeightExceedsCap = errors.New("hyperliquid budget: weight exceeds configured cap")

// Priority selects which budget slice a call may draw from
// (contract hl-rate-budget v1.0 §4/W4).
type Priority int

const (
	// PriorityBackground is sync/scanner traffic: shared budget only.
	PriorityBackground Priority = iota
	// PriorityInteractive is the live/interactive read path: reserve first,
	// then shared.
	PriorityInteractive
)

func (p Priority) String() string {
	switch p {
	case PriorityInteractive:
		return "interactive"
	default:
		return "background"
	}
}

const (
	budgetDefaultPause = time.Second
	// budgetWindow is the strict rolling window for both buckets (H2): the
	// admitted weight in ANY 60s window never exceeds the configured cap.
	budgetWindow  = 60 * time.Second
	budgetMaxWait = 24 * time.Hour
)

// Budget is the global weighted admission log shared by the sync and live HL
// clients. It keeps exact admission timestamps for the last 60s (strict
// sliding window; buckets start empty, so a burst can never admit more than
// the per-minute budget). Two windows model the contract: an interactive
// reserve plus the shared remainder. Background may use only shared;
// interactive drains the reserve first and then shared. A 429 pauses every
// client until the Retry-After deadline (global backoff).
type Budget struct {
	mu sync.Mutex

	sharedCap  float64
	reserveCap float64
	shared     []budgetAdmission
	reserve    []budgetAdmission

	pausedUntil time.Time

	nowFn   func() time.Time
	sleepFn func(context.Context, time.Duration) error
}

type budgetAdmission struct {
	at     time.Time
	weight float64
}

// NewBudget builds the budget from per-minute weights. Values are clamped:
// total >= 1, 0 <= reserve <= total.
func NewBudget(weightPerMin, reservePerMin int) *Budget {
	if weightPerMin < 1 {
		weightPerMin = 1
	}
	if reservePerMin < 0 {
		reservePerMin = 0
	}
	if reservePerMin > weightPerMin {
		reservePerMin = weightPerMin
	}
	return &Budget{
		sharedCap:  float64(weightPerMin - reservePerMin),
		reserveCap: float64(reservePerMin),
	}
}

func (b *Budget) now() time.Time {
	if b != nil && b.nowFn != nil {
		return b.nowFn()
	}
	return time.Now()
}

func (b *Budget) sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	if b.sleepFn != nil {
		return b.sleepFn(ctx, d)
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Acquire blocks until weight can be admitted for the given priority without
// exceeding the rolling 60s window, or ctx is cancelled.
func (b *Budget) Acquire(ctx context.Context, weight int, p Priority) error {
	if b == nil {
		return nil
	}
	if weight < 1 {
		weight = 1
	}
	w := float64(weight)
	// Fail fast when the request can never fit: a zero shared bucket (reserve
	// == total) must not stall background sync for budgetMaxWait (R3).
	if p == PriorityBackground && w > b.sharedCap+1e-9 {
		return ErrBudgetWeightExceedsCap
	}
	if p == PriorityInteractive && w > b.reserveCap+b.sharedCap+1e-9 {
		return ErrBudgetWeightExceedsCap
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		now := b.now()
		b.mu.Lock()
		if now.Before(b.pausedUntil) {
			wait := b.pausedUntil.Sub(now)
			b.mu.Unlock()
			slog.Warn("hyperliquid budget paused",
				"priority", p.String(), "weight", weight, "wait_ms", wait.Milliseconds())
			if err := b.sleep(ctx, wait); err != nil {
				return err
			}
			continue
		}
		if b.takeLocked(now, w, p) {
			b.mu.Unlock()
			return nil
		}
		wait := b.waitLocked(now, w, p)
		b.mu.Unlock()
		if wait <= 0 {
			wait = time.Millisecond
		}
		slog.Debug("hyperliquid budget wait",
			"priority", p.String(), "weight", weight, "wait_ms", wait.Milliseconds())
		if err := b.sleep(ctx, wait); err != nil {
			return err
		}
	}
}

// Report429 applies the global pause. A missing/zero Retry-After falls back
// to a one-second pause (the pacer still applies its exponential backoff).
func (b *Budget) Report429(retryAfter time.Duration) {
	if b == nil {
		return
	}
	if retryAfter <= 0 {
		retryAfter = budgetDefaultPause
	}
	b.mu.Lock()
	until := b.now().Add(retryAfter)
	if until.After(b.pausedUntil) {
		b.pausedUntil = until
	}
	b.mu.Unlock()
	slog.Warn("hyperliquid 429 global pause", "retry_after_ms", retryAfter.Milliseconds())
}

// PausedUntil reports the current global pause deadline (tests/observability).
func (b *Budget) PausedUntil() time.Time {
	if b == nil {
		return time.Time{}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pausedUntil
}

// pruneLocked drops admissions that fell out of the half-open 60s window.
func (b *Budget) pruneLocked(list []budgetAdmission, now time.Time) []budgetAdmission {
	cutoff := now.Add(-budgetWindow)
	i := 0
	for i < len(list) && !list[i].at.After(cutoff) {
		i++
	}
	if i == 0 {
		return list
	}
	out := make([]budgetAdmission, len(list)-i)
	copy(out, list[i:])
	return out
}

func admissionWeight(list []budgetAdmission) float64 {
	var sum float64
	for _, e := range list {
		sum += e.weight
	}
	return sum
}

func budgetMin(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

// takeLocked admits weight at now when the rolling window allows it.
func (b *Budget) takeLocked(now time.Time, w float64, p Priority) bool {
	b.shared = b.pruneLocked(b.shared, now)
	b.reserve = b.pruneLocked(b.reserve, now)
	if p == PriorityBackground {
		if admissionWeight(b.shared)+w <= b.sharedCap+1e-9 {
			b.shared = append(b.shared, budgetAdmission{at: now, weight: w})
			return true
		}
		return false
	}
	reserveAvail := b.reserveCap - admissionWeight(b.reserve)
	if reserveAvail < 0 {
		reserveAvail = 0
	}
	useReserve := budgetMin(reserveAvail, w)
	needShared := w - useReserve
	sharedAvail := b.sharedCap - admissionWeight(b.shared)
	if sharedAvail < 0 {
		sharedAvail = 0
	}
	if needShared > sharedAvail+1e-9 {
		return false
	}
	if useReserve > 0 {
		b.reserve = append(b.reserve, budgetAdmission{at: now, weight: useReserve})
	}
	if needShared > 0 {
		b.shared = append(b.shared, budgetAdmission{at: now, weight: needShared})
	}
	return true
}

// waitLocked returns how long until the sliding window frees enough weight.
func (b *Budget) waitLocked(now time.Time, w float64, p Priority) time.Duration {
	b.shared = b.pruneLocked(b.shared, now)
	b.reserve = b.pruneLocked(b.reserve, now)
	if p == PriorityBackground {
		return waitForExpiry(b.shared, b.sharedCap, w, now)
	}
	reserveAvail := b.reserveCap - admissionWeight(b.reserve)
	if reserveAvail < 0 {
		reserveAvail = 0
	}
	sharedAvail := b.sharedCap - admissionWeight(b.shared)
	if sharedAvail < 0 {
		sharedAvail = 0
	}
	deficit := w - (reserveAvail + sharedAvail)
	if deficit <= 0 {
		return 0
	}
	return waitCombined(b.reserve, b.shared, deficit, now)
}

func waitForExpiry(list []budgetAdmission, cap, w float64, now time.Time) time.Duration {
	deficit := admissionWeight(list) + w - cap
	if deficit <= 0 {
		return 0
	}
	for _, e := range list {
		deficit -= e.weight
		if deficit <= 1e-9 {
			return e.at.Add(budgetWindow).Sub(now)
		}
	}
	return budgetMaxWait
}

func waitCombined(reserve, shared []budgetAdmission, deficit float64, now time.Time) time.Duration {
	i, j := 0, 0
	for i < len(reserve) || j < len(shared) {
		var next budgetAdmission
		if i < len(reserve) && (j >= len(shared) || !shared[j].at.Before(reserve[i].at)) {
			next = reserve[i]
			i++
		} else {
			next = shared[j]
			j++
		}
		deficit -= next.weight
		if deficit <= 1e-9 {
			return next.at.Add(budgetWindow).Sub(now)
		}
	}
	return budgetMaxWait
}

// ParseRetryAfter parses a 429 Retry-After header: either delta-seconds or an
// HTTP-date. Invalid/negative values return 0 (caller falls back).
func ParseRetryAfter(raw string, now time.Time) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if secs, err := strconv.Atoi(raw); err == nil {
		if secs < 0 {
			return 0
		}
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(raw); err == nil {
		d := t.Sub(now)
		if d < 0 {
			return 0
		}
		return d
	}
	return 0
}
