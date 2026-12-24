package tradergroup

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/trader"
)

func TestSummaryUsable_FreshnessBoundary(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	fresh := now.Add(-15 * time.Minute)
	stale := now.Add(-15*time.Minute - time.Nanosecond)
	if !summaryUsable(groupSummary{ComputedAt: fresh}, now) {
		t.Error("exactly 15m old summary must be usable")
	}
	if summaryUsable(groupSummary{ComputedAt: stale}, now) {
		t.Error(">15m old summary must be stale")
	}
	if !summaryUsable(groupSummary{ComputedAt: now.Add(time.Minute)}, now) {
		t.Error("future computed_at must be treated as fresh")
	}
	var zero groupSummary
	if summaryUsable(zero, now) {
		t.Error("zero computed_at must be stale")
	}
}

func TestPeriodWindow_DaysAndBounds(t *testing.T) {
	now := time.Date(2026, 12, 23, 15, 30, 0, 0, time.UTC)
	cases := []struct {
		period string
		days   int
	}{
		{trader.Period1D, 1},
		{trader.Period7D, 7},
		{trader.Period30D, 30},
		{"90D", 90},
		{trader.PeriodALL, 400},
	}
	for _, tc := range cases {
		days, fromDay, toDay := periodWindow(tc.period, now)
		if days != tc.days {
			t.Errorf("%s days=%d want %d", tc.period, days, tc.days)
		}
		if toDay != now.Truncate(24*time.Hour) {
			t.Errorf("%s toDay=%v want today UTC", tc.period, toDay)
		}
		wantFrom := now.AddDate(0, 0, -tc.days).Truncate(24 * time.Hour)
		if !fromDay.Equal(wantFrom) {
			t.Errorf("%s fromDay=%v want %v", tc.period, fromDay, wantFrom)
		}
	}
}

func TestGroupItemFromSummary_UsesLiveMetadataAndFollows(t *testing.T) {
	gid := uuid.New()
	updated := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	g := groupBase{
		id:            gid,
		name:          "live-name",
		description:   "live-desc",
		isFavorite:    true,
		notifyEnabled: true,
		updatedAt:     updated,
	}
	av, upnl, roi, vol, wr := 100.0, -5.0, 0.25, 1000.0, 0.6
	s := groupSummary{
		GroupID:        gid,
		Period:         trader.Period30D,
		MemberCount:    3,
		WindowDays:     30,
		AccountValue:   &av,
		UnrealizedPnL:  &upnl,
		ROI:            &roi,
		Volume:         &vol,
		OpenPositions:  7,
		WinRate:        &wr,
		DataStatus:     "ready",
		Partial:        true,
		MissingWallets: 1,
		ComputedAt:     time.Now().UTC(),
	}
	item := groupItemFromSummary(g, s, 2)
	if item.ID != gid || item.Name != "live-name" || item.Description != "live-desc" ||
		!item.IsFavorite || !item.NotifyEnabled || !item.UpdatedAt.Equal(updated) {
		t.Fatalf("live metadata not preserved: %+v", item)
	}
	if item.FollowedCount != 2 {
		t.Errorf("followed count=%d want live 2", item.FollowedCount)
	}
	if item.MemberCount != 3 || item.WindowDays != 30 || item.OpenPositions != 7 ||
		item.DataStatus != "ready" || !item.Partial || item.MissingWallets != 1 {
		t.Errorf("summary fields mismatch: %+v", item)
	}
	if item.AccountValue == nil || *item.AccountValue != av ||
		item.UnrealizedPnL == nil || *item.UnrealizedPnL != upnl ||
		item.ROI == nil || *item.ROI != roi || item.Volume == nil || *item.Volume != vol ||
		item.WinRate == nil || *item.WinRate != wr {
		t.Errorf("summary pointer fields mismatch: %+v", item)
	}
	// Returned pointers must not alias the summary row.
	*item.AccountValue = 999
	if *s.AccountValue != av {
		t.Error("item must clone summary pointer values")
	}
}

func TestGroupSummaryWorker_QueueCoalesceNonBlockingDropAndCounters(t *testing.T) {
	w := newGroupSummaryWorker(nil)
	w.queue = make(chan groupSummaryJob, 1)
	g1, g2 := uuid.New(), uuid.New()
	j1 := groupSummaryJob{groupID: g1, period: trader.Period30D}
	j2 := groupSummaryJob{groupID: g2, period: trader.Period30D}

	if !w.enqueue(j1) {
		t.Fatal("first enqueue must be accepted")
	}
	if w.enqueue(j1) {
		t.Error("duplicate requested job must coalesce to false")
	}
	if w.enqueue(j2) {
		t.Error("full queue must drop new job")
	}
	if c := w.counters(); c.Queued != 1 || c.Dropped != 1 {
		t.Errorf("queued=%d dropped=%d want 1/1", c.Queued, c.Dropped)
	}
	got := <-w.queue
	if got != j1 {
		t.Errorf("queued job=%+v want %+v", got, j1)
	}
	w.clearPending(got)
	if !w.enqueue(j2) {
		t.Error("enqueue after drain must succeed")
	}
	if c := w.counters(); c.Queued != 2 {
		t.Errorf("queued=%d want 2", c.Queued)
	}
	if w.enqueue(groupSummaryJob{period: trader.Period30D}) {
		t.Error("nil group id must not enqueue")
	}
	w.recordStaleReads(4)
	if c := w.counters(); c.StaleReads != 4 {
		t.Errorf("stale_reads=%d want 4", c.StaleReads)
	}
}

func TestGroupSummaryWorker_RequiredEnqueueMarksPendingDirty(t *testing.T) {
	w := newGroupSummaryWorker(nil)
	w.queue = make(chan groupSummaryJob, 1)
	gid := uuid.New()
	job := groupSummaryJob{groupID: gid, period: trader.Period30D}
	if !w.enqueue(job) {
		t.Fatal("first enqueue must succeed")
	}
	before := w.counters()
	if !w.enqueueRequired(job) {
		t.Fatal("required enqueue on pending job must be accepted as dirty")
	}
	if c := w.counters(); c.Queued != before.Queued || c.Dropped != before.Dropped {
		t.Errorf("dirty mark must not duplicate queued/dropped: before=%+v after=%+v", before, c)
	}
	w.mu.Lock()
	_, pending := w.pending[job]
	_, dirty := w.dirty[job]
	w.mu.Unlock()
	if !pending || !dirty {
		t.Errorf("pending=%v dirty=%v want both true", pending, dirty)
	}
	if w.enqueueRequired(job) != true {
		t.Error("repeated required enqueue must stay dirty")
	}
	// Draining/clearing pending also clears the dirty marker.
	<-w.queue
	w.clearPending(job)
	w.mu.Lock()
	_, pending = w.pending[job]
	_, dirty = w.dirty[job]
	w.mu.Unlock()
	if pending || dirty {
		t.Errorf("clearPending must clear pending+dirty: pending=%v dirty=%v", pending, dirty)
	}
}

func TestGroupSummaryWorker_StartStopsOnContextCancel(t *testing.T) {
	w := newGroupSummaryWorker(nil)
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
		t.Fatal("summary worker did not stop on context cancellation")
	}
}
