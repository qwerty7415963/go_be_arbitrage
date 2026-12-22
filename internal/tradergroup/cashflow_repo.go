package tradergroup

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/trader"
)

const (
	cashflowLookbackDays = 180
	cashflowFreshness    = time.Hour
	cashflowFetchLimit   = 500
	cashflowMaxPages     = 100
	cashflowRepairBatch  = 200
	maxCashflowErrorLen  = 500
)

// CashflowFetcher is the paginated transfer seam used by the background
// cash-flow worker. It is wired to trader.Service.Transfers in App and is
// never invoked from List.
type CashflowFetcher func(ctx context.Context, venueCode, addr string, days, limit int, cursor string) (*trader.TransfersPage, error)

// CashflowCounters exposes worker/read-path cash-flow observability counters.
type CashflowCounters struct {
	Queued     int64
	Refreshed  int64
	Failed     int64
	Dropped    int64
	StaleReads int64
}

type walletCashflowState struct {
	Status        string
	LookbackDays  int
	LastSuccessAt *time.Time
	LastAttemptAt time.Time
	Attempts      int
	NextRetryAt   *time.Time
	LastError     *string
}

func normalizeWalletKey(venueID uuid.UUID, addr string) walletKey {
	return walletKey{
		venueID: venueID,
		addr:    strings.ToLower(strings.TrimSpace(addr)),
	}
}

// requiredLookbackDays maps a group-list period to its lookback requirement.
// ALL (and any unknown period) has no satisfiable 180-day lookback and returns
// 0, which disables both cash-flow reads and enqueue for that request.
func requiredLookbackDays(period string) int {
	switch period {
	case trader.Period1D:
		return 1
	case trader.Period7D:
		return 7
	case trader.Period30D:
		return 30
	case "90D":
		return 90
	case trader.PeriodALL:
		return 0
	default:
		return 0
	}
}

// cashflowStateValid reports whether persisted state can satisfy a list read
// for requiredDays at now. A ready state with zero daily rows is valid.
func cashflowStateValid(st *walletCashflowState, now time.Time, requiredDays int) bool {
	if st == nil || requiredDays <= 0 {
		return false
	}
	if st.Status != "ready" {
		return false
	}
	if st.LastSuccessAt == nil {
		return false
	}
	if now.Sub(*st.LastSuccessAt) > cashflowFreshness {
		return false
	}
	if st.LookbackDays < requiredDays {
		return false
	}
	return true
}

// transferCashFlow returns the signed cash-flow contribution of one transfer,
// matching the legacy live walletCashFlows formula.
func transferCashFlow(tr trader.TransferDTO) float64 {
	amt := 0.0
	if tr.UsdcValue != nil {
		amt = *tr.UsdcValue
	} else if tr.Amount != nil {
		amt = *tr.Amount
	}
	cf := amt
	if tr.IsDeposit != nil {
		if !*tr.IsDeposit {
			cf = -amt
		}
	} else if tr.Type == "withdraw" {
		cf = -amt
	}
	return cf
}

// aggregateCashflows sums signed transfer cash flows by UTC day.
func aggregateCashflows(rows []trader.TransferDTO) map[time.Time]float64 {
	out := make(map[time.Time]float64, len(rows))
	for _, tr := range rows {
		day := tr.Time.UTC().Truncate(24 * time.Hour)
		out[day] += transferCashFlow(tr)
	}
	return out
}

// loadGroupCashflows performs the fixed two-query batch read used by List:
// (1) wallet cash-flow state for all unique member keys and (2) daily rows for
// the requested UTC window. It never calls any live fetcher. For ALL
// (requiredDays == 0) it performs no query and returns no valid keys.
func (r *Repository) loadGroupCashflows(ctx context.Context, keys []walletKey, requiredDays int, fromDay, toDay, now time.Time) (map[walletKey]map[time.Time]float64, map[walletKey]bool, []walletKey) {
	flows := map[walletKey]map[time.Time]float64{}
	valid := map[walletKey]bool{}
	if len(keys) == 0 {
		return flows, valid, nil
	}
	if requiredDays <= 0 {
		return flows, valid, nil
	}

	vids, addrs := splitKeys(keys)
	invalidAll := func() []walletKey {
		out := make([]walletKey, 0, len(keys))
		for _, k := range keys {
			out = append(out, normalizeWalletKey(k.venueID, k.addr))
		}
		return out
	}

	r.cashflowQueries.Add(1)
	states := map[walletKey]*walletCashflowState{}
	srows, err := r.pool.Query(ctx, `
		SELECT venue_id, wallet_address, status, lookback_days, last_success_at,
		       last_attempt_at, attempts, next_retry_at, last_error
		FROM trader_wallet_cashflow_state
		WHERE (venue_id, wallet_address) IN (SELECT unnest($1::uuid[]), unnest($2::text[]))`,
		vids, addrs)
	if err != nil {
		return flows, valid, invalidAll()
	}
	for srows.Next() {
		var vid uuid.UUID
		var addr string
		st := &walletCashflowState{}
		if err := srows.Scan(&vid, &addr, &st.Status, &st.LookbackDays, &st.LastSuccessAt,
			&st.LastAttemptAt, &st.Attempts, &st.NextRetryAt, &st.LastError); err != nil {
			srows.Close()
			return flows, valid, invalidAll()
		}
		states[normalizeWalletKey(vid, addr)] = st
	}
	srows.Close()
	if rowsErr := srows.Err(); rowsErr != nil {
		return flows, valid, invalidAll()
	}

	var invalid []walletKey
	var validKeys []walletKey
	for _, k := range keys {
		nk := normalizeWalletKey(k.venueID, k.addr)
		if cashflowStateValid(states[nk], now, requiredDays) {
			valid[nk] = true
			validKeys = append(validKeys, nk)
		} else {
			invalid = append(invalid, nk)
		}
	}
	if len(validKeys) == 0 {
		return flows, valid, invalid
	}

	// Read daily rows only for valid keys.
	vids, addrs = splitKeys(validKeys)
	r.cashflowQueries.Add(1)
	drows, err := r.pool.Query(ctx, `
		SELECT venue_id, wallet_address, stat_date, cashflow
		FROM trader_wallet_daily_cashflow
		WHERE (venue_id, wallet_address) IN (SELECT unnest($1::uuid[]), unnest($2::text[]))
		  AND stat_date >= $3::date AND stat_date <= $4::date`,
		vids, addrs, fromDay.UTC(), toDay.UTC())
	if err != nil {
		for k := range valid {
			delete(valid, k)
		}
		flows = map[walletKey]map[time.Time]float64{}
		invalid = append(invalid, validKeys...)
		return flows, valid, invalid
	}
	for drows.Next() {
		var vid uuid.UUID
		var addr string
		var d time.Time
		var cf float64
		if err := drows.Scan(&vid, &addr, &d, &cf); err != nil {
			drows.Close()
			for k := range valid {
				delete(valid, k)
			}
			flows = map[walletKey]map[time.Time]float64{}
			invalid = append(invalid, validKeys...)
			return flows, valid, invalid
		}
		k := normalizeWalletKey(vid, addr)
		if !valid[k] {
			continue
		}
		day := d.UTC().Truncate(24 * time.Hour)
		m := flows[k]
		if m == nil {
			m = map[time.Time]float64{}
			flows[k] = m
		}
		m[day] += cf
	}
	drows.Close()
	if rowsErr := drows.Err(); rowsErr != nil {
		for k := range valid {
			delete(valid, k)
		}
		flows = map[walletKey]map[time.Time]float64{}
		invalid = append(invalid, validKeys...)
		return flows, valid, invalid
	}
	return flows, valid, invalid
}

func truncateCashflowError(err error) string {
	if err == nil {
		return ""
	}
	s := err.Error()
	runes := []rune(s)
	if len(runes) <= maxCashflowErrorLen {
		return s
	}
	return string(runes[:maxCashflowErrorLen])
}
