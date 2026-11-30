package realtime

import (
	"sync"
	"time"
)

// Tracker holds realtime counters and status (thread-safe).
type Tracker struct {
	mu sync.Mutex

	Enabled bool

	CoinSubscriptions    int
	PriorityWallets      int
	PrioritySubs         int
	TotalSubscriptions   int
	SubscriptionWarn     int
	SubscriptionLimit    int
	NotifyWatchedWallets int
	PriorityUniqueUsers  int

	LastTradeAt         *time.Time
	LastFillProcessedAt *time.Time

	FillsMatchedTotal           int64
	FillsEnrichedTotal          int64
	FillsEnrichmentDroppedTotal int64
	FillsDedupedTotal           int64
	RestQueueDepth              int
	RestWeightUsed1m            int
	Rest429Total                int64
	GapBackfillsTotal           int64
	GapBackfillFailuresTotal    int64

	FailedCoinSubscriptions []string
	FailedPriorityWallets   []string
}

func NewTracker() *Tracker {
	return &Tracker{
		SubscriptionWarn:        900,
		SubscriptionLimit:       1000,
		FailedCoinSubscriptions: []string{},
		FailedPriorityWallets:   []string{},
	}
}

func (t *Tracker) RealtimeStatus() Status {
	t.mu.Lock()
	defer t.mu.Unlock()
	st := Status{
		Enabled:                     t.Enabled,
		CoinSubscriptions:           t.CoinSubscriptions,
		PriorityWallets:             t.PriorityWallets,
		PrioritySubscriptions:       t.PrioritySubs,
		TotalSubscriptions:          t.TotalSubscriptions,
		SubscriptionWarn:            t.SubscriptionWarn,
		SubscriptionLimit:           t.SubscriptionLimit,
		NotifyWatchedWallets:        t.NotifyWatchedWallets,
		PriorityUniqueUsers:         t.PriorityUniqueUsers,
		FillsMatchedTotal:           t.FillsMatchedTotal,
		FillsEnrichedTotal:          t.FillsEnrichedTotal,
		FillsEnrichmentDroppedTotal: t.FillsEnrichmentDroppedTotal,
		FillsDedupedTotal:           t.FillsDedupedTotal,
		RestQueueDepth:              t.RestQueueDepth,
		RestWeightUsed1m:            t.RestWeightUsed1m,
		Rest429Total:                t.Rest429Total,
		GapBackfillsTotal:           t.GapBackfillsTotal,
		GapBackfillFailuresTotal:    t.GapBackfillFailuresTotal,
		FailedCoinSubscriptions:     append([]string{}, t.FailedCoinSubscriptions...),
		FailedPriorityWallets:       append([]string{}, t.FailedPriorityWallets...),
	}
	if t.LastTradeAt != nil {
		s := t.LastTradeAt.UTC().Format("2006-01-02T15:04:05Z07:00")
		st.LastTradeAt = &s
	}
	if t.LastFillProcessedAt != nil {
		s := t.LastFillProcessedAt.UTC().Format("2006-01-02T15:04:05Z07:00")
		st.LastFillProcessedAt = &s
	}
	if st.FailedCoinSubscriptions == nil {
		st.FailedCoinSubscriptions = []string{}
	}
	if st.FailedPriorityWallets == nil {
		st.FailedPriorityWallets = []string{}
	}
	return st
}

// Setters
func (t *Tracker) SetEnabled(v bool) { t.mu.Lock(); t.Enabled = v; t.mu.Unlock() }
