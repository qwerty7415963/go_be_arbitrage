package tradergroup

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/qwerty7415963/go_be_arbitrage/internal/trader"
)

const summaryFreshness = 15 * time.Minute

// errSummaryVersionChanged means a membership mutation invalidated the group
// while the summary was being computed; the stale result must not be published.
var errSummaryVersionChanged = errors.New("group summary membership version changed")

// groupBase is the live metadata row for a user's group. Metric fields are
// never read from this struct; they come from either a fresh summary row or
// the shared live aggregation path.
type groupBase struct {
	id            uuid.UUID
	name          string
	description   string
	isFavorite    bool
	notifyEnabled bool
	createdAt     time.Time
	updatedAt     time.Time
}

// groupSummary mirrors one trader_group_summaries row.
type groupSummary struct {
	GroupID        uuid.UUID
	Period         string
	MemberCount    int
	WindowDays     int
	AccountValue   *float64
	UnrealizedPnL  *float64
	ROI            *float64
	Volume         *float64
	OpenPositions  int
	WinRate        *float64
	DataStatus     string
	Partial        bool
	MissingWallets int
	ComputedAt     time.Time
}

func summaryUsable(s groupSummary, now time.Time) bool {
	return now.Sub(s.ComputedAt) <= summaryFreshness
}

func periodWindow(period string, now time.Time) (days int, fromDay, toDay time.Time) {
	days = 30
	var fromDate time.Time
	switch period {
	case trader.Period1D:
		days = 1
		fromDate = now.AddDate(0, 0, -1)
	case trader.Period7D:
		days = 7
		fromDate = now.AddDate(0, 0, -7)
	case trader.Period30D:
		days = 30
		fromDate = now.AddDate(0, 0, -30)
	case "90D":
		days = 90
		fromDate = now.AddDate(0, 0, -90)
	case trader.PeriodALL:
		days = 400
		fromDate = now.AddDate(0, 0, -400)
	}
	fromDay = fromDate.Truncate(24 * time.Hour)
	toDay = now.Truncate(24 * time.Hour)
	return days, fromDay, toDay
}

func (r *Repository) loadGroupBases(ctx context.Context, userID uuid.UUID, params ListGroupsParams) ([]groupBase, error) {
	q := `SELECT id, name, description, is_favorite, notify_enabled, created_at, updated_at
		FROM trader_groups WHERE user_id = $1`
	args := []interface{}{userID}
	if params.Search != "" {
		q += ` AND (name ILIKE $2 OR description ILIKE $2)`
		args = append(args, "%"+params.Search+"%")
	}
	if params.Favorite != nil {
		idx := len(args) + 1
		q += ` AND is_favorite = $` + itoa(idx)
		args = append(args, *params.Favorite)
	}
	q += ` ORDER BY name ASC`
	rows, err := r.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var groups []groupBase
	for rows.Next() {
		var g groupBase
		if err := rows.Scan(&g.id, &g.name, &g.description, &g.isFavorite, &g.notifyEnabled, &g.createdAt, &g.updatedAt); err != nil {
			return nil, err
		}
		groups = append(groups, g)
	}
	return groups, rows.Err()
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func (r *Repository) loadGroupFollowedCounts(ctx context.Context, groupIDs []uuid.UUID, userID uuid.UUID) map[uuid.UUID]int {
	out := map[uuid.UUID]int{}
	if len(groupIDs) == 0 {
		return out
	}
	frows, err := r.pool.Query(ctx, `
			SELECT m.group_id, COUNT(DISTINCT f.wallet_address)::int
			FROM trader_group_members m
			LEFT JOIN trader_follows f
			  ON f.venue_id = m.venue_id AND f.wallet_address = m.wallet_address AND f.user_id = $2
			WHERE m.group_id = ANY($1)
			GROUP BY m.group_id`, groupIDs, userID)
	if err == nil {
		for frows.Next() {
			var gid uuid.UUID
			var n int
			if err := frows.Scan(&gid, &n); err == nil {
				out[gid] = n
			}
		}
		frows.Close()
	}
	return out
}

func (r *Repository) loadGroupMemberships(ctx context.Context, groupIDs []uuid.UUID) (map[uuid.UUID][]walletKey, []walletKey, error) {
	groupWallets := map[uuid.UUID][]walletKey{}
	allKeys := []walletKey{}
	if len(groupIDs) == 0 {
		return groupWallets, allKeys, nil
	}
	mrows, err := r.pool.Query(ctx, `
		SELECT group_id, venue_id, wallet_address
		FROM trader_group_members
		WHERE group_id = ANY($1)`, groupIDs)
	if err != nil {
		return nil, nil, err
	}
	defer mrows.Close()
	for mrows.Next() {
		var gid uuid.UUID
		var vid uuid.UUID
		var addr string
		if err := mrows.Scan(&gid, &vid, &addr); err != nil {
			return nil, nil, err
		}
		k := walletKey{venueID: vid, addr: lowerTrim(addr)}
		groupWallets[gid] = append(groupWallets[gid], k)
		allKeys = append(allKeys, k)
	}
	if err := mrows.Err(); err != nil {
		return nil, nil, err
	}
	return groupWallets, uniqueKeys(allKeys), nil
}

// computeGroupItemsLive reloads memberships for the supplied groups and runs
// the shared live aggregation path. Used for List fallback and summary refresh.
func (r *Repository) computeGroupItemsLive(ctx context.Context, groups []groupBase, period string, now time.Time) ([]*GroupListItem, error) {
	groupIDs := make([]uuid.UUID, 0, len(groups))
	for _, g := range groups {
		groupIDs = append(groupIDs, g.id)
	}
	groupWallets, allKeys, err := r.loadGroupMemberships(ctx, groupIDs)
	if err != nil {
		return nil, err
	}
	return r.computeGroupItems(ctx, groups, groupWallets, allKeys, nil, period, now)
}

// computeGroupItems is the single source of truth for group metric
// aggregation. It is shared by the live List path/fallback and the summary
// worker so summary parity is enforced by construction.
func (r *Repository) computeGroupItems(ctx context.Context, groups []groupBase, groupWallets map[uuid.UUID][]walletKey, allKeys []walletKey, followed map[uuid.UUID]int, period string, now time.Time) ([]*GroupListItem, error) {
	days, fromDay, toDay := periodWindow(period, now)

	// batch fetch wallet data
	summaryAV := map[walletKey]*float64{}
	positionsUPNL := map[walletKey]*float64{}
	positionsCount := map[walletKey]int{}
	syncStatus := map[walletKey]string{}
	syncLast := map[walletKey]*time.Time{}
	periodMetrics := map[walletKey]*trader.PeriodMetrics{}
	equityDays := map[walletKey][]struct {
		date  time.Time
		start *float64
		end   *float64
	}{}
	latestEquityEnd := map[walletKey]*float64{}
	equityInWindow := map[walletKey]bool{}

	if len(allKeys) > 0 {
		vids, addrs := splitKeys(allKeys)

		// summary
		srows, err := r.pool.Query(ctx, `
			SELECT venue_id, wallet_address, account_value
			FROM trader_position_summary
			WHERE (venue_id, wallet_address) IN (SELECT unnest($1::uuid[]), unnest($2::text[]))`, vids, addrs)
		if err == nil {
			for srows.Next() {
				var vid uuid.UUID
				var addr string
				var av *float64
				if err := srows.Scan(&vid, &addr, &av); err != nil {
					continue
				}
				summaryAV[walletKey{venueID: vid, addr: lowerTrim(addr)}] = av
			}
			srows.Close()
		}

		// positions aggregate
		prows, err := r.pool.Query(ctx, `
			SELECT venue_id, wallet_address, SUM(unrealized_pnl), COUNT(*)::int
			FROM trader_positions
			WHERE (venue_id, wallet_address) IN (SELECT unnest($1::uuid[]), unnest($2::text[]))
			GROUP BY venue_id, wallet_address`, vids, addrs)
		if err == nil {
			for prows.Next() {
				var vid uuid.UUID
				var addr string
				var upnl *float64
				var cnt int
				if err := prows.Scan(&vid, &addr, &upnl, &cnt); err != nil {
					continue
				}
				k := walletKey{venueID: vid, addr: lowerTrim(addr)}
				positionsUPNL[k] = upnl
				positionsCount[k] = cnt
			}
			prows.Close()
		}

		// sync state
		ssrows, err := r.pool.Query(ctx, `
			SELECT venue_id, wallet_address, sync_status, last_positions_sync_at
			FROM trader_sync_state
			WHERE (venue_id, wallet_address) IN (SELECT unnest($1::uuid[]), unnest($2::text[]))`, vids, addrs)
		if err == nil {
			for ssrows.Next() {
				var vid uuid.UUID
				var addr string
				var status string
				var last *time.Time
				if err := ssrows.Scan(&vid, &addr, &status, &last); err != nil {
					continue
				}
				k := walletKey{venueID: vid, addr: lowerTrim(addr)}
				syncStatus[k] = status
				syncLast[k] = last
			}
			ssrows.Close()
		}

		// period metrics
		pmrows, err := r.pool.Query(ctx, `
			SELECT venue_id, wallet_address, period, as_of, pnl, realized_pnl, roi, win_rate, trade_count, volume, gross_profit, gross_loss,
				profit_factor, avg_trade_pnl, long_count, long_wins, short_count, short_wins,
				max_drawdown_pct, avg_holding_time_sec, last_trade_at, data_status, is_partial, calculation_version
			FROM trader_period_metrics
			WHERE period = $1 AND (venue_id, wallet_address) IN (SELECT unnest($2::uuid[]), unnest($3::text[]))`, period, vids, addrs)
		if err == nil {
			for pmrows.Next() {
				var prow periodRow
				var vid uuid.UUID
				var addr string
				var pmPeriod *string
				var asOf *time.Time
				var pnl, realizedPnL, roi, winRate, volume, grossProfit, grossLoss, profitFactor, avgTradePnL, maxDD, avgHold *float64
				var tradeCount, longCount, longWins, shortCount, shortWins *int64
				var lastTradeAt *time.Time
				var dataStatus *string
				var isPartial *bool
				var calcVer *int
				if err := pmrows.Scan(&vid, &addr, &pmPeriod, &asOf, &pnl, &realizedPnL, &roi, &winRate, &tradeCount, &volume, &grossProfit, &grossLoss,
					&profitFactor, &avgTradePnL, &longCount, &longWins, &shortCount, &shortWins,
					&maxDD, &avgHold, &lastTradeAt, &dataStatus, &isPartial, &calcVer); err != nil {
					continue
				}
				prow.Period = pmPeriod
				prow.AsOf = asOf
				prow.PnL = pnl
				prow.RealizedPnL = realizedPnL
				prow.ROI = roi
				prow.WinRate = winRate
				prow.TradeCount = tradeCount
				prow.Volume = volume
				prow.GrossProfit = grossProfit
				prow.GrossLoss = grossLoss
				prow.ProfitFactor = profitFactor
				prow.AvgTradePnL = avgTradePnL
				prow.LongCount = longCount
				prow.LongWins = longWins
				prow.ShortCount = shortCount
				prow.ShortWins = shortWins
				prow.MaxDrawdownPct = maxDD
				prow.AvgHoldingTimeSec = avgHold
				prow.LastTradeAt = lastTradeAt
				prow.DataStatus = dataStatus
				prow.IsPartial = isPartial
				prow.CalculationVersion = calcVer
				pm := prow.toMetrics(vid, "", lowerTrim(addr), nil)
				periodMetrics[walletKey{venueID: vid, addr: lowerTrim(addr)}] = pm
			}
			pmrows.Close()
		}

		// equity days
		erows, err := r.pool.Query(ctx, `
			SELECT venue_id, wallet_address, stat_date,
			       COALESCE(start_equity_perp, start_equity) AS start_equity,
			       COALESCE(end_equity_perp, end_equity) AS end_equity
			FROM trader_equity_daily
			WHERE (venue_id, wallet_address) IN (SELECT unnest($1::uuid[]), unnest($2::text[]))`, vids, addrs)
		if err == nil {
			for erows.Next() {
				var vid uuid.UUID
				var addr string
				var d time.Time
				var s, e *float64
				if err := erows.Scan(&vid, &addr, &d, &s, &e); err != nil {
					continue
				}
				k := walletKey{venueID: vid, addr: lowerTrim(addr)}
				equityDays[k] = append(equityDays[k], struct {
					date  time.Time
					start *float64
					end   *float64
				}{date: d, start: s, end: e})
				if e != nil {
					if cur, ok := latestEquityEnd[k]; !ok || cur == nil {
						v := *e
						latestEquityEnd[k] = &v
					}
				}
			}
			erows.Close()
		}
		// fix latestEquityEnd to max date
		latestEquityEnd = map[walletKey]*float64{}
		for k, wdays := range equityDays {
			var latest time.Time
			var val *float64
			for _, d := range wdays {
				if d.end != nil && (val == nil || d.date.After(latest)) {
					v := *d.end
					val = &v
					latest = d.date
				}
			}
			latestEquityEnd[k] = val
		}
	}

	for k, wdays := range equityDays {
		for _, d := range wdays {
			if d.start != nil && d.end != nil && !d.date.Before(fromDay) && !d.date.After(toDay) {
				equityInWindow[k] = true
			}
		}
	}

	// DB-only batch cash-flow read (no live fetchers in the request path).
	requiredDays := requiredLookbackDays(period)
	var (
		cashflows     map[walletKey]map[time.Time]float64
		cashflowValid map[walletKey]bool
		invalidCFKeys []walletKey
	)
	if len(allKeys) > 0 {
		cashflows, cashflowValid, invalidCFKeys = r.loadGroupCashflows(ctx, allKeys, requiredDays, fromDay, toDay, now)
		if r.cashflowWorker != nil && requiredDays > 0 && len(invalidCFKeys) > 0 {
			r.cashflowWorker.recordStaleReads(int64(len(invalidCFKeys)))
			for _, k := range invalidCFKeys {
				r.cashflowWorker.enqueue(k)
			}
		}
	}

	items := make([]*GroupListItem, 0, len(groups))
	for _, g := range groups {
		wallets := groupWallets[g.id]
		memberCount := len(wallets)

		item := &GroupListItem{
			ID:            g.id,
			Name:          g.name,
			Description:   g.description,
			IsFavorite:    g.isFavorite,
			NotifyEnabled: g.notifyEnabled,
			MemberCount:   memberCount,
			FollowedCount: followed[g.id],
			UpdatedAt:     g.updatedAt,
			OpenPositions: 0,
		}

		if memberCount == 0 {
			item.DataStatus = "empty"
			item.Partial = false
			item.MissingWallets = 0
			items = append(items, item)
			continue
		}

		var (
			accountValueSum float64
			hasAccountValue bool
			unrealizedSum   float64
			hasUnrealized   bool
			openPosSum      int
			missing         int
			membersWithData int
			allReady        = true
			newest          time.Time
			hasTS           bool
		)
		var (
			volumeSum float64
			hasVolume bool
			winSum    int64
			totalCnt  int64
			hasWinDen bool
		)

		// TWR aggregation per day
		dayAgg := map[time.Time]struct {
			start float64
			end   float64
			has   bool
		}{}
		dayFlow := map[time.Time]float64{}
		flowsOK := true

		for _, wl := range wallets {
			k := wl
			// account value
			av := summaryAV[k]
			if av == nil {
				av = latestEquityEnd[k]
			}
			hasWalletData := false
			if av != nil {
				accountValueSum += *av
				hasAccountValue = true
				hasWalletData = true
			}

			// unrealized pnl
			upnl := positionsUPNL[k]
			posCount := positionsCount[k]
			if upnl != nil {
				unrealizedSum += *upnl
				hasUnrealized = true
				hasWalletData = true
			}
			openPosSum += posCount
			if posCount > 0 {
				hasWalletData = true
			}

			// sync status
			ss := syncStatus[k]
			last := syncLast[k]
			ready := ss == "ready"
			if last != nil {
				if now.Sub(*last) > 15*time.Minute {
					ready = false
				}
			} else if ss == "ready" {
				ready = false
			}
			if ss != "ready" {
				ready = false
			}
			if !ready {
				allReady = false
			}
			if hasWalletData {
				if last != nil {
					if !hasTS || last.After(newest) {
						newest = *last
						hasTS = true
					}
				}
			}

			if !hasWalletData {
				missing++
			} else {
				membersWithData++
			}

			// period metrics
			pm := periodMetrics[k]
			if pm != nil {
				if pm.Volume != nil {
					volumeSum += *pm.Volume
					hasVolume = true
				}
				if pm.LongCount != nil {
					winSum += int64Or(pm.LongWins) + int64Or(pm.ShortWins)
					totalCnt += int64Or(pm.LongCount) + int64Or(pm.ShortCount)
					hasWinDen = true
				}
			}

			// TWR equity days
			for _, d := range equityDays[k] {
				if d.start != nil && d.end != nil {
					entry := dayAgg[d.date]
					entry.start += *d.start
					entry.end += *d.end
					entry.has = true
					dayAgg[d.date] = entry
				}
			}
			// ledger cash flows (DB only; invalid/missing -> partial, ROI null)
			cf, ok := cashflows[k], cashflowValid[k]
			if !ok {
				flowsOK = false
			} else {
				for d, v := range cf {
					dayFlow[d] += v
				}
			}
		}

		// anyStale: newest member data >24h
		anyStale := false
		if membersWithData > 0 {
			if !hasTS || now.Sub(newest) > 24*time.Hour {
				anyStale = true
			}
		}
		allHaveEquity := true
		for _, wl := range wallets {
			if !equityInWindow[wl] {
				allHaveEquity = false
				break
			}
		}

		// build points
		var points []TWREquityPoint
		for d, v := range dayAgg {
			if d.Before(fromDay) || d.After(toDay) {
				continue
			}
			if !v.has {
				continue
			}
			end := v.end - dayFlow[d]
			pt := TWREquityPoint{Date: d, Start: v.start, End: end, Valid: v.start > 0}
			points = append(points, pt)
		}
		roi := TWRChain(points)

		if hasAccountValue {
			v := accountValueSum
			item.AccountValue = &v
		}
		if hasUnrealized {
			v := unrealizedSum
			item.UnrealizedPnL = &v
		}
		item.OpenPositions = openPosSum
		item.MissingWallets = missing
		item.Partial = missing > 0 || !allReady || anyStale || !flowsOK
		if hasVolume {
			v := volumeSum
			item.Volume = &v
		}
		if hasWinDen && totalCnt > 0 {
			v := float64(winSum) / float64(totalCnt)
			item.WinRate = &v
		}
		if allHaveEquity && flowsOK {
			item.ROI = roi
		} else {
			item.ROI = nil
		}
		item.DataStatus = DeriveGroupStatus(memberCount, membersWithData, allReady, anyStale)
		item.WindowDays = days

		items = append(items, item)
	}
	return items, nil
}

func (r *Repository) loadGroupSummaries(ctx context.Context, groupIDs []uuid.UUID, period string) (map[uuid.UUID]groupSummary, error) {
	out := map[uuid.UUID]groupSummary{}
	if len(groupIDs) == 0 {
		return out, nil
	}
	rows, err := r.pool.Query(ctx, `
		SELECT group_id, period, member_count, window_days, account_value,
		       unrealized_pnl, roi, volume, open_positions, win_rate,
		       data_status, partial, missing_wallets, computed_at
		FROM trader_group_summaries
		WHERE group_id = ANY($1) AND period = $2`, groupIDs, period)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var s groupSummary
		if err := rows.Scan(&s.GroupID, &s.Period, &s.MemberCount, &s.WindowDays,
			&s.AccountValue, &s.UnrealizedPnL, &s.ROI, &s.Volume, &s.OpenPositions,
			&s.WinRate, &s.DataStatus, &s.Partial, &s.MissingWallets, &s.ComputedAt); err != nil {
			return nil, err
		}
		out[s.GroupID] = s
	}
	return out, rows.Err()
}

func groupItemFromSummary(g groupBase, s groupSummary, followedCount int) *GroupListItem {
	item := &GroupListItem{
		ID:             g.id,
		Name:           g.name,
		Description:    g.description,
		IsFavorite:     g.isFavorite,
		NotifyEnabled:  g.notifyEnabled,
		MemberCount:    s.MemberCount,
		FollowedCount:  followedCount,
		WindowDays:     s.WindowDays,
		AccountValue:   cloneFloat(s.AccountValue),
		UnrealizedPnL:  cloneFloat(s.UnrealizedPnL),
		ROI:            cloneFloat(s.ROI),
		Volume:         cloneFloat(s.Volume),
		OpenPositions:  s.OpenPositions,
		WinRate:        cloneFloat(s.WinRate),
		UpdatedAt:      g.updatedAt,
		DataStatus:     s.DataStatus,
		Partial:        s.Partial,
		MissingWallets: s.MissingWallets,
	}
	return item
}

func cloneFloat(p *float64) *float64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func summaryFromItem(item *GroupListItem, period string, computedAt time.Time) groupSummary {
	return groupSummary{
		GroupID:        item.ID,
		Period:         period,
		MemberCount:    item.MemberCount,
		WindowDays:     item.WindowDays,
		AccountValue:   cloneFloat(item.AccountValue),
		UnrealizedPnL:  cloneFloat(item.UnrealizedPnL),
		ROI:            cloneFloat(item.ROI),
		Volume:         cloneFloat(item.Volume),
		OpenPositions:  item.OpenPositions,
		WinRate:        cloneFloat(item.WinRate),
		DataStatus:     item.DataStatus,
		Partial:        item.Partial,
		MissingWallets: item.MissingWallets,
		ComputedAt:     computedAt,
	}
}

const upsertGroupSummarySQL = `
		INSERT INTO trader_group_summaries
			(group_id, period, member_count, window_days, account_value, unrealized_pnl,
			 roi, volume, open_positions, win_rate, data_status, partial, missing_wallets, computed_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
		ON CONFLICT (group_id, period) DO UPDATE SET
			member_count = EXCLUDED.member_count,
			window_days = EXCLUDED.window_days,
			account_value = EXCLUDED.account_value,
			unrealized_pnl = EXCLUDED.unrealized_pnl,
			roi = EXCLUDED.roi,
			volume = EXCLUDED.volume,
			open_positions = EXCLUDED.open_positions,
			win_rate = EXCLUDED.win_rate,
			data_status = EXCLUDED.data_status,
			partial = EXCLUDED.partial,
			missing_wallets = EXCLUDED.missing_wallets,
			computed_at = EXCLUDED.computed_at`

func groupSummaryUpsertArgs(s groupSummary) []any {
	return []any{s.GroupID, s.Period, s.MemberCount, s.WindowDays, s.AccountValue, s.UnrealizedPnL,
		s.ROI, s.Volume, s.OpenPositions, s.WinRate, s.DataStatus, s.Partial, s.MissingWallets, s.ComputedAt}
}

func (r *Repository) upsertGroupSummary(ctx context.Context, s groupSummary) error {
	_, err := r.pool.Exec(ctx, upsertGroupSummarySQL, groupSummaryUpsertArgs(s)...)
	return err
}

// ensureAndReadSummaryVersion creates the per-group version row when missing
// and returns the committed version that a refresh must match at publish time.
// A version row serializes membership invalidations (same transaction as the
// membership mutation) against summary publication.
func (r *Repository) ensureAndReadSummaryVersion(ctx context.Context, groupID uuid.UUID) (int64, bool, error) {
	if _, err := r.pool.Exec(ctx, `
		INSERT INTO trader_group_summary_versions (group_id, version)
		SELECT $1, 0 WHERE EXISTS (SELECT 1 FROM trader_groups WHERE id = $1)
		ON CONFLICT (group_id) DO NOTHING`, groupID); err != nil {
		return 0, false, err
	}
	var version int64
	err := r.pool.QueryRow(ctx,
		`SELECT version FROM trader_group_summary_versions WHERE group_id = $1`, groupID).Scan(&version)
	if err == pgx.ErrNoRows {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return version, true, nil
}

// publishGroupSummary atomically verifies the membership version is unchanged
// and upserts the summary. The row lock (FOR SHARE) serializes with the
// invalidation transaction's UPDATE on the version row + summary DELETE:
// whichever tx wins, a stale summary can never remain visible.
func (r *Repository) publishGroupSummary(ctx context.Context, groupID uuid.UUID, expectedVersion int64, s groupSummary) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var current int64
	err = tx.QueryRow(ctx,
		`SELECT version FROM trader_group_summary_versions WHERE group_id = $1 FOR SHARE`, groupID).Scan(&current)
	if err == pgx.ErrNoRows {
		// Group was deleted; its summary rows cascade away.
		return nil
	}
	if err != nil {
		return err
	}
	if current != expectedVersion {
		return errSummaryVersionChanged
	}
	if _, err := tx.Exec(ctx, upsertGroupSummarySQL, groupSummaryUpsertArgs(s)...); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// refreshGroupSummary computes and upserts one (group, period) summary using
// the shared live aggregation path. The membership version is captured before
// loading memberships and re-checked atomically at publish; a concurrent
// invalidation rejects the stale result (errSummaryVersionChanged). Failures
// leave any existing row untouched.
func (r *Repository) refreshGroupSummary(ctx context.Context, groupID uuid.UUID, period string, now time.Time) error {
	version, exists, err := r.ensureAndReadSummaryVersion(ctx, groupID)
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	groupWallets, allKeys, err := r.loadGroupMemberships(ctx, []uuid.UUID{groupID})
	if err != nil {
		return err
	}
	items, err := r.computeGroupItems(ctx, []groupBase{{id: groupID}}, groupWallets, allKeys, nil, period, now)
	if err != nil {
		return err
	}
	if len(items) == 0 {
		return nil
	}
	if r.summaryBeforePublish != nil {
		r.summaryBeforePublish(groupID, period)
	}
	return r.publishGroupSummary(ctx, groupID, version, summaryFromItem(items[0], period, now))
}

// invalidateGroupSummariesTx bumps the group's membership version and deletes
// all period summaries inside the caller's membership mutation transaction.
func (r *Repository) invalidateGroupSummariesTx(ctx context.Context, tx pgx.Tx, groupID uuid.UUID) error {
	if _, err := tx.Exec(ctx, `
		INSERT INTO trader_group_summary_versions (group_id, version)
		VALUES ($1, 1)
		ON CONFLICT (group_id) DO UPDATE SET
			version = trader_group_summary_versions.version + 1`, groupID); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM trader_group_summaries WHERE group_id = $1`, groupID)
	return err
}

// scheduleRequiredSummaryRefresh enqueues a refresh that is not lost when the
// same (group_id, period) job is already queued or in flight.
func (r *Repository) scheduleRequiredSummaryRefresh(groupID uuid.UUID, period string) {
	if r.summaryWorker != nil {
		r.summaryWorker.enqueueRequired(groupSummaryJob{groupID: groupID, period: period})
	}
}

func lowerTrim(s string) string {
	b := []byte(s)
	start := 0
	for start < len(b) && (b[start] == ' ' || b[start] == '\t' || b[start] == '\n' || b[start] == '\r') {
		start++
	}
	end := len(b)
	for end > start && (b[end-1] == ' ' || b[end-1] == '\t' || b[end-1] == '\n' || b[end-1] == '\r') {
		end--
	}
	b = b[start:end]
	for i := range b {
		if b[i] >= 'A' && b[i] <= 'Z' {
			b[i] += 'a' - 'A'
		}
	}
	return string(b)
}
