// Command hlmock is a deterministic local Hyperliquid /info mock used by the
// k6 performance suite. It is never wired into production; the backend reaches
// it via the server -hl-base-url flag.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"time"
)

type infoRequest struct {
	Type      string `json:"type"`
	User      string `json:"user"`
	Dex       string `json:"dex"`
	StartTime int64  `json:"startTime"`
	EndTime   int64  `json:"endTime"`
}

type mock struct {
	now func() time.Time
}

func main() {
	addr := flag.String("addr", "127.0.0.1:18081", "listen address")
	flag.Parse()

	srv := &http.Server{
		Addr:              *addr,
		Handler:           newMux(time.Now),
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("hlmock listening on http://%s", *addr)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		fmt.Fprintln(os.Stderr, "hlmock:", err)
		os.Exit(1)
	}
}

func newMux(now func() time.Time) http.Handler {
	m := &mock{now: now}
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("/Mainnet/leaderboard", func(w http.ResponseWriter, _ *http.Request) {
		// Empty board keeps background discovery from inserting real wallets
		// while still exercising the decode path in perf runs.
		writeJSON(w, http.StatusOK, map[string]any{"leaderboardRows": []any{}})
	})
	mux.HandleFunc("/info", m.handleInfo)
	return mux
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (m *mock) handleInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST only"})
		return
	}
	var req infoRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	now := m.now().UTC()
	nowMs := now.UnixMilli()
	switch req.Type {
	case "meta":
		// Empty universe: FetchPerpCoins returns an error and the backend WS
		// trade discovery never subscribes to mainnet coins during perf runs.
		writeJSON(w, http.StatusOK, map[string]any{"universe": []any{}})
	case "perpDexs":
		writeJSON(w, http.StatusOK, []any{nil})
	case "allMids":
		writeJSON(w, http.StatusOK, map[string]string{
			"BTC": "61500", "ETH": "3050", "SOL": "155", "USDC": "1",
		})
	case "clearinghouseState":
		if req.Dex != "" {
			writeJSON(w, http.StatusOK, emptyClearinghouse(nowMs))
			return
		}
		writeJSON(w, http.StatusOK, clearinghouse(nowMs))
	case "spotClearinghouseState":
		writeJSON(w, http.StatusOK, map[string]any{
			"balances": []any{
				map[string]any{"coin": "USDC", "token": 0, "total": "25000", "hold": "1000", "entryNtl": "25000"},
				map[string]any{"coin": "BTC", "token": 1, "total": "0.5", "hold": "0.01", "entryNtl": "29000"},
			},
		})
	case "userFills":
		writeJSON(w, http.StatusOK, buildFills(now))
	case "userFillsByTime":
		writeJSON(w, http.StatusOK, filterFills(buildFills(now), req.StartTime, req.EndTime))
	case "userFunding":
		writeJSON(w, http.StatusOK, filterFunding(buildFunding(now), req.StartTime, req.EndTime))
	case "frontendOpenOrders", "openOrders":
		if req.Dex != "" {
			writeJSON(w, http.StatusOK, []any{})
			return
		}
		writeJSON(w, http.StatusOK, openOrders(nowMs))
	case "historicalOrders":
		writeJSON(w, http.StatusOK, historicalOrders(nowMs))
	case "userNonFundingLedgerUpdates":
		writeJSON(w, http.StatusOK, filterLedger(buildLedger(now), req.StartTime))
	case "portfolio":
		writeJSON(w, http.StatusOK, buildPortfolio(now))
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported type: " + req.Type})
	}
}

func emptyClearinghouse(nowMs int64) map[string]any {
	return map[string]any{
		"marginSummary": map[string]string{
			"accountValue": "0", "totalNtlPos": "0", "totalMarginUsed": "0",
		},
		"crossMarginSummary": map[string]string{
			"accountValue": "0", "totalNtlPos": "0", "totalMarginUsed": "0",
		},
		"withdrawable":   "0",
		"assetPositions": []any{},
		"time":           nowMs,
	}
}

func clearinghouse(nowMs int64) map[string]any {
	return map[string]any{
		"marginSummary": map[string]string{
			"accountValue": "125000.5", "totalNtlPos": "36500", "totalMarginUsed": "7300",
		},
		"crossMarginSummary": map[string]string{
			"accountValue": "125000.5", "totalNtlPos": "36500", "totalMarginUsed": "7300",
		},
		"withdrawable": "110000",
		"assetPositions": []any{
			map[string]any{
				"type": "oneWay",
				"position": map[string]any{
					"coin": "BTC", "szi": "0.5", "entryPx": "60000",
					"positionValue": "30750", "unrealizedPnl": "750",
					"returnOnEquity": "0.0246", "liquidationPx": "40000",
					"marginUsed": "6100", "maxLeverage": "50",
					"leverage": map[string]any{"type": "cross", "value": "5"},
				},
			},
			map[string]any{
				"type": "oneWay",
				"position": map[string]any{
					"coin": "ETH", "szi": "-2", "entryPx": "3100",
					"positionValue": "-5750", "unrealizedPnl": "-50",
					"returnOnEquity": "-0.0079", "liquidationPx": "4500",
					"marginUsed": "1200", "maxLeverage": "25",
					"leverage": map[string]any{"type": "isolated", "value": 10},
				},
			},
		},
		"time": nowMs,
	}
}

// buildFills returns 20 deterministic round trips (40 fills) newest-first.
// Cycle k opens (2 + k*20) hours ago and closes one hour later, so the last
// two cycles fall inside 24H, ~9 inside 7D and all 20 inside 30D.
func buildFills(now time.Time) []map[string]any {
	coins := []string{"BTC", "ETH", "SOL"}
	out := make([]map[string]any, 0, 40)
	for k := 0; k < 20; k++ {
		coin := coins[k%len(coins)]
		base := map[string]float64{"BTC": 60000, "ETH": 3000, "SOL": 150}[coin]
		size := map[string]float64{"BTC": 0.1, "ETH": 2, "SOL": 20}[coin]
		long := k%3 != 1
		entry := base + float64(k)*25
		move := 120.0 + float64(k)*3.5
		if !long {
			move = -move
		}
		exit := entry + move
		pnl := move * size
		if k%5 == 4 {
			pnl = -pnl
		}
		openAt := now.Add(-time.Duration(2+k*20) * time.Hour).UnixMilli()
		closeAt := openAt + int64(time.Hour/time.Millisecond)
		dirOpen, dirClose, openSide, closeSide := "Open Long", "Close Long", "B", "A"
		if !long {
			dirOpen, dirClose, openSide, closeSide = "Open Short", "Close Short", "A", "B"
		}
		baseTid := int64(1_000_000 - k*2)
		out = append(out,
			mockFill(coin, openSide, dirOpen, entry, size, openAt, baseTid+1, 0, 0.75),
			mockFill(coin, closeSide, dirClose, exit, size, closeAt, baseTid, pnl, 0.75),
		)
	}
	// Newest-first by time, then tid.
	for i := 1; i < len(out); i++ {
		for j := i; j > 0; j-- {
			a, b := out[j], out[j-1]
			at, bt := a["time"].(int64), b["time"].(int64)
			swap := at > bt || (at == bt && a["tid"].(int64) > b["tid"].(int64))
			if !swap {
				break
			}
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func mockFill(coin, side, dir string, px, sz float64, tsMs, tid int64, pnl, fee float64) map[string]any {
	return map[string]any{
		"coin": coin, "px": trimFloat(px), "sz": trimFloat(sz), "side": side,
		"time": tsMs, "startPosition": "0", "dir": dir,
		"closedPnl": trimFloat(pnl), "hash": fmt.Sprintf("0xmockfill%08x", tid),
		"oid": 900000 + tid, "tid": tid, "crossed": true,
		"fee": trimFloat(fee), "feeToken": "USDC",
	}
}

func trimFloat(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func filterFills(fills []map[string]any, startMs, endMs int64) []map[string]any {
	out := make([]map[string]any, 0, len(fills))
	for _, f := range fills {
		ts := f["time"].(int64)
		if startMs > 0 && ts < startMs {
			continue
		}
		if endMs > 0 && ts > endMs {
			continue
		}
		out = append(out, f)
	}
	return out
}

func buildFunding(now time.Time) []map[string]any {
	out := make([]map[string]any, 0, 10)
	coins := []string{"BTC", "ETH"}
	for i := 0; i < 10; i++ {
		usdc := -1.25 - float64(i)*0.1
		if i%3 == 0 {
			usdc = 0.8 + float64(i)*0.05
		}
		out = append(out, map[string]any{
			"time": now.Add(-time.Duration(2+i*48) * time.Hour).UnixMilli(),
			"hash": fmt.Sprintf("0xmockfund%08x", i),
			"delta": map[string]any{
				"type": "funding", "coin": coins[i%len(coins)],
				"usdc": trimFloat(usdc), "szi": "0.5",
				"fundingRate": "0.0001", "nSamples": nil,
			},
		})
	}
	return out
}

func filterFunding(items []map[string]any, startMs, endMs int64) []map[string]any {
	out := make([]map[string]any, 0, len(items))
	for _, it := range items {
		ts := it["time"].(int64)
		if startMs > 0 && ts < startMs {
			continue
		}
		if endMs > 0 && ts > endMs {
			continue
		}
		out = append(out, it)
	}
	return out
}

func openOrders(nowMs int64) []map[string]any {
	return []map[string]any{
		orderRow("BTC", "B", "58000", "0.05", 101, nowMs-5*60*1000),
		orderRow("ETH", "A", "3200", "2", 102, nowMs-10*60*1000),
		orderRow("SOL", "B", "140", "20", 103, nowMs-15*60*1000),
	}
}

func orderRow(coin, side, limitPx, sz string, oid, ts int64) map[string]any {
	return map[string]any{
		"coin": coin, "limitPx": limitPx, "oid": oid, "side": side, "sz": sz,
		"timestamp": ts, "orderType": "Limit", "origSz": sz,
		"reduceOnly": false, "triggerCondition": "", "triggerPx": "",
		"isTrigger": false, "isPositionTpsl": false, "children": []any{},
	}
}

func historicalOrders(nowMs int64) []map[string]any {
	return []map[string]any{
		{"order": orderRow("BTC", "B", "59000", "0.1", 201, nowMs-2*60*60*1000), "status": "filled", "statusTimestamp": nowMs - 90*60*1000},
		{"order": orderRow("ETH", "A", "3150", "1.5", 202, nowMs-5*60*60*1000), "status": "canceled", "statusTimestamp": nowMs - 4*60*60*1000},
		{"order": orderRow("SOL", "B", "145", "10", 203, nowMs-26*60*60*1000), "status": "filled", "statusTimestamp": nowMs - 25*60*60*1000},
	}
}

func buildLedger(now time.Time) []map[string]any {
	return []map[string]any{
		{
			"time": now.Add(-3 * 24 * time.Hour).UnixMilli(), "hash": "0xmockledger0001",
			"delta": map[string]any{"type": "deposit", "token": "USDC", "amount": "5000", "usdc": "5000"},
		},
		{
			"time": now.Add(-10 * 24 * time.Hour).UnixMilli(), "hash": "0xmockledger0002",
			"delta": map[string]any{"type": "withdraw", "token": "USDC", "amount": "1000", "usdc": "1000"},
		},
		{
			"time": now.Add(-15 * 24 * time.Hour).UnixMilli(), "hash": "0xmockledger0003",
			"delta": map[string]any{
				"type": "internalTransfer", "token": "USDC", "amount": "500", "usdc": "500",
				"destination": "0x1111111111111111111111111111111111111111",
			},
		},
	}
}

func filterLedger(items []map[string]any, startMs int64) []map[string]any {
	out := make([]map[string]any, 0, len(items))
	for _, it := range items {
		if startMs > 0 && it["time"].(int64) < startMs {
			continue
		}
		out = append(out, it)
	}
	return out
}

type portfolioSpec struct {
	count int
	step  time.Duration
	base  float64
	stepV float64
}

func buildPortfolio(now time.Time) []any {
	specs := map[string]portfolioSpec{
		"day":         {count: 12, step: 2 * time.Hour, base: 121000, stepV: 120},
		"week":        {count: 8, step: 24 * time.Hour, base: 118000, stepV: 600},
		"month":       {count: 30, step: 24 * time.Hour, base: 100000, stepV: 500},
		"allTime":     {count: 30, step: 24 * time.Hour, base: 70000, stepV: 1200},
		"perpDay":     {count: 12, step: 2 * time.Hour, base: 99000, stepV: 100},
		"perpWeek":    {count: 8, step: 24 * time.Hour, base: 96000, stepV: 500},
		"perpMonth":   {count: 30, step: 24 * time.Hour, base: 80000, stepV: 450},
		"perpAllTime": {count: 30, step: 24 * time.Hour, base: 55000, stepV: 1000},
	}
	order := []string{"day", "week", "month", "allTime", "perpDay", "perpWeek", "perpMonth", "perpAllTime"}
	out := make([]any, 0, len(order))
	for _, name := range order {
		sp := specs[name]
		av := make([][2]any, 0, sp.count)
		pnl := make([][2]any, 0, sp.count)
		start := now.Add(-time.Duration(sp.count-1) * sp.step)
		for i := 0; i < sp.count; i++ {
			ts := start.Add(time.Duration(i) * sp.step).UnixMilli()
			val := sp.base + float64(i)*sp.stepV
			p := (float64(i) - float64(sp.count)/2) * 250
			av = append(av, [2]any{ts, trimFloat(val)})
			pnl = append(pnl, [2]any{ts, trimFloat(p)})
		}
		out = append(out, []any{name, map[string]any{
			"accountValueHistory": av,
			"pnlHistory":          pnl,
			"vlm":                 "250000",
		}})
	}
	return out
}
