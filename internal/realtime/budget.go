package realtime

import (
	"fmt"
)

// Subscription budget helpers (contract section 6).
const (
	FeedsPerPriorityWallet = 2
)

type SubscriptionBudget struct {
	Coins    int // N
	Priority int // P
	FeedsPer int // F
	Warn     int
	Limit    int
}

func (b SubscriptionBudget) Total() int {
	f := b.FeedsPer
	if f == 0 {
		f = FeedsPerPriorityWallet
	}
	return b.Coins + b.Priority*f
}

func (b SubscriptionBudget) Validate() error {
	f := b.FeedsPer
	if f == 0 {
		f = FeedsPerPriorityWallet
	}
	if b.Priority < 0 || b.Priority >= 10 {
		return fmt.Errorf("priority wallets must be in [0,10): %d", b.Priority)
	}
	if b.Warn < 0 || b.Limit <= 0 || b.Warn >= b.Limit {
		return fmt.Errorf("invalid warn/limit: %d/%d", b.Warn, b.Limit)
	}
	if b.Limit > 1000 {
		return fmt.Errorf("limit exceeds 1000: %d", b.Limit)
	}
	total := b.Coins + b.Priority*f
	if total >= b.Limit {
		return fmt.Errorf("subscription total %d >= limit %d", total, b.Limit)
	}
	if total >= 1000 {
		return fmt.Errorf("subscription total %d >= 1000", total)
	}
	return nil
}

func (b SubscriptionBudget) WarnExceeded() bool {
	return b.Total() >= b.Warn
}
