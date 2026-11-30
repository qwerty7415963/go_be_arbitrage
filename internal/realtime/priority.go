package realtime

import (
	"sort"
	"time"
)

// WatchedWallet describes a notify-watched wallet and its relationship timestamps.
type WatchedWallet struct {
	VenueID         string
	WalletAddress   string
	HasGroupAlert   bool // active Telegram group alert
	FollowCreatedAt *time.Time
	GroupAddedAt    *time.Time
}

// relationshipTime returns the minimum applicable timestamp for ordering.
func (w WatchedWallet) relationshipTime() time.Time {
	var ts []time.Time
	if w.FollowCreatedAt != nil {
		ts = append(ts, *w.FollowCreatedAt)
	}
	if w.GroupAddedAt != nil {
		ts = append(ts, *w.GroupAddedAt)
	}
	if len(ts) == 0 {
		return time.Time{}
	}
	min := ts[0]
	for _, t := range ts[1:] {
		if t.Before(min) {
			min = t
		}
	}
	return min
}

// SelectPriorityWallets returns the deterministic priority wallet set of size p
// (capped). Tier 1: wallets with active Telegram group alert. Tier 2: rest.
// Within tier: oldest relationship first, then wallet_address ASC.
func SelectPriorityWallets(wallets []WatchedWallet, p int) []string {
	if p < 0 {
		p = 0
	}
	if p > 8 {
		p = 8
	}
	tier1 := []WatchedWallet{}
	tier2 := []WatchedWallet{}
	for _, w := range wallets {
		if w.HasGroupAlert {
			tier1 = append(tier1, w)
		} else {
			tier2 = append(tier2, w)
		}
	}
	sortTier := func(ws []WatchedWallet) {
		sort.SliceStable(ws, func(i, j int) bool {
			ti, tj := ws[i].relationshipTime(), ws[j].relationshipTime()
			// zero time sorts last? Contract: oldest first; missing -> treat as now? Use zero as oldest? We'll treat zero as max.
			if ti.IsZero() && !tj.IsZero() {
				return false
			}
			if !ti.IsZero() && tj.IsZero() {
				return true
			}
			if !ti.Equal(tj) {
				return ti.Before(tj)
			}
			return ws[i].WalletAddress < ws[j].WalletAddress
		})
	}
	sortTier(tier1)
	sortTier(tier2)
	ordered := append([]WatchedWallet{}, tier1...)
	ordered = append(ordered, tier2...)
	out := []string{}
	seen := map[string]bool{}
	for _, w := range ordered {
		if seen[w.WalletAddress] {
			continue
		}
		seen[w.WalletAddress] = true
		out = append(out, w.WalletAddress)
		if len(out) >= p {
			break
		}
	}
	return out
}
