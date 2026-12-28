package broker_test

import (
	"context"
	"errors"
	"math"
	"testing"

	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/abi"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/broker"
)

func approx(t *testing.T, got, want float64, label string) {
	t.Helper()
	if math.Abs(got-want) > 1e-9*math.Max(1, math.Abs(want)) {
		t.Fatalf("%s: got %.12f want %.12f", label, got, want)
	}
}

func f64ptr(v float64) *float64 { return &v }

func TestMarketFillPrice_BuySellFormula(t *testing.T) {
	buyPrice, buyUnitFee, err := broker.MarketFillPrice(abi.SideBuy, 100, 10, 5)
	if err != nil {
		t.Fatalf("buy: %v", err)
	}
	approx(t, buyPrice, 100*(1+10.0/1e4)*(1+5.0/1e4), "buy price")
	approx(t, buyUnitFee, 100*(1+10.0/1e4)*(5.0/1e4), "buy unit fee")

	sellPrice, sellUnitFee, err := broker.MarketFillPrice(abi.SideSell, 100, 10, 5)
	if err != nil {
		t.Fatalf("sell: %v", err)
	}
	approx(t, sellPrice, 100*(1-10.0/1e4)*(1-5.0/1e4), "sell price")
	approx(t, sellUnitFee, 100*(1-10.0/1e4)*(5.0/1e4), "sell unit fee")

	for _, tc := range []struct {
		name string
		side string
		open float64
	}{
		{"zero open", abi.SideBuy, 0},
		{"negative open", abi.SideBuy, -1},
		{"nan open", abi.SideBuy, math.NaN()},
		{"bad side", "hold", 100},
	} {
		if _, _, err := broker.MarketFillPrice(tc.side, tc.open, 1, 1); err == nil {
			t.Fatalf("%s: expected error", tc.name)
		}
	}
	if _, _, err := broker.MarketFillPrice(abi.SideBuy, 100, math.NaN(), 1); err == nil {
		t.Fatalf("nan slippage: expected error")
	}
}

func TestSimulationBroker_FillsAtNextBarOpen(t *testing.T) {
	venue, instrument := uuid.New(), uuid.New()
	cfg := broker.Config{
		VenueID:      venue,
		InstrumentID: instrument,
		Fees:         broker.MapFeeSchedule{venue: 5},
		Slippage: broker.FallbackBpsModel{
			OverrideBps: f64ptr(10),
			Liquidity:   broker.MapLiquiditySchedule{{VenueID: venue, InstrumentID: instrument}: 25},
		},
	}
	b := broker.NewSimulationBroker(cfg)
	ctx := context.Background()
	buy := abi.Intent{Type: "market", Side: "buy", Symbol: "BTCUSDT", Quantity: 0.5, LimitPrice: 0, ClientRef: "s-1"}
	sell := abi.Intent{Type: "market", Side: "sell", Symbol: "BTCUSDT", Quantity: 0.25, LimitPrice: 0, ClientRef: "s-2"}
	if res, err := b.SubmitIntent(ctx, buy); err != nil || !res.Accepted {
		t.Fatalf("submit buy: %+v err=%v", res, err)
	}
	if res, err := b.SubmitIntent(ctx, sell); err != nil || !res.Accepted {
		t.Fatalf("submit sell: %+v err=%v", res, err)
	}
	if b.PendingCount() != 2 {
		t.Fatalf("pending=%d want 2", b.PendingCount())
	}
	if len(b.Fills()) != 0 {
		t.Fatalf("no fills before next bar")
	}
	fills, err := b.OnBar(ctx, abi.Candle{Open: 100, High: 101, Low: 99, Close: 100.5, Volume: 10, TS: 1700003600000})
	if err != nil {
		t.Fatalf("OnBar: %v", err)
	}
	if len(fills) != 2 {
		t.Fatalf("fills=%d want 2", len(fills))
	}
	approx(t, fills[0].Price, 100*(1+10.0/1e4)*(1+5.0/1e4), "buy fill price")
	approx(t, fills[1].Price, 100*(1-10.0/1e4)*(1-5.0/1e4), "sell fill price")
	approx(t, fills[0].Fee, 0.5*100*(1+10.0/1e4)*(5.0/1e4), "buy fee amount")
	approx(t, fills[1].Fee, 0.25*100*(1-10.0/1e4)*(5.0/1e4), "sell fee amount")
	if fills[0].Side != "buy" || fills[1].Side != "sell" || fills[0].Qty != 0.5 || fills[1].Qty != 0.25 {
		t.Fatalf("fill order/fields mismatch: %+v", fills)
	}
	if fills[0].TS != 1700003600000 || fills[0].Open != 100 {
		t.Fatalf("fill ts/open mismatch: %+v", fills[0])
	}
	if b.PendingCount() != 0 || len(b.Fills()) != 2 {
		t.Fatalf("broker state after fill: pending=%d fills=%d", b.PendingCount(), len(b.Fills()))
	}
	next, err := b.OnBar(ctx, abi.Candle{Open: 105, TS: 1700007200000})
	if err != nil || len(next) != 0 {
		t.Fatalf("second bar should have no fills: %v err=%v", next, err)
	}
}

func TestResolveTakerBps_DefaultWhenMissing(t *testing.T) {
	venue := uuid.New()
	if got := broker.ResolveTakerBps(nil, venue); got != broker.DefaultTakerFeeBps {
		t.Fatalf("nil schedule: got %d want %d", got, broker.DefaultTakerFeeBps)
	}
	if got := broker.ResolveTakerBps(broker.MapFeeSchedule{}, venue); got != 5 {
		t.Fatalf("missing schedule row: got %d want 5", got)
	}
	sched := broker.MapFeeSchedule{venue: 2}
	if got := broker.ResolveTakerBps(sched, venue); got != 2 {
		t.Fatalf("schedule row: got %d want 2", got)
	}
	if got := broker.ResolveTakerBps(sched, uuid.New()); got != 5 {
		t.Fatalf("other venue fallback: got %d want 5", got)
	}

	b := broker.NewSimulationBroker(broker.Config{VenueID: venue, InstrumentID: uuid.New()})
	ctx := context.Background()
	if _, err := b.SubmitIntent(ctx, abi.Intent{Type: "market", Side: "buy", Symbol: "BTCUSDT", Quantity: 1}); err != nil {
		t.Fatalf("submit: %v", err)
	}
	fills, err := b.OnBar(ctx, abi.Candle{Open: 200, TS: 1})
	if err != nil {
		t.Fatalf("OnBar: %v", err)
	}
	approx(t, fills[0].Price, 200*(1+5.0/1e4), "default fee fill price")
	if fills[0].FeeBps != 5 {
		t.Fatalf("fee bps=%d want 5", fills[0].FeeBps)
	}
}

func TestFallbackBpsModel_OverrideWinsOverLiquidity(t *testing.T) {
	venue, instrument := uuid.New(), uuid.New()
	liq := broker.MapLiquiditySchedule{{VenueID: venue, InstrumentID: instrument}: 12}
	model := broker.FallbackBpsModel{OverrideBps: f64ptr(3), Liquidity: liq}
	if got := model.SlippageBps(venue, instrument); got != 3 {
		t.Fatalf("override should win: got %v want 3", got)
	}
	model = broker.FallbackBpsModel{Liquidity: liq}
	if got := model.SlippageBps(venue, instrument); got != 12 {
		t.Fatalf("liquidity fallback: got %v want 12", got)
	}
	model = broker.FallbackBpsModel{Liquidity: broker.MapLiquiditySchedule{}}
	if got := model.SlippageBps(venue, instrument); got != 0 {
		t.Fatalf("missing liquidity should be 0: got %v", got)
	}
	model = broker.FallbackBpsModel{OverrideBps: f64ptr(-4), Liquidity: liq}
	if got := model.SlippageBps(venue, instrument); got != 0 {
		t.Fatalf("negative override clamps to 0: got %v", got)
	}

	b := broker.NewSimulationBroker(broker.Config{
		VenueID: venue, InstrumentID: instrument,
		Fees:     broker.MapFeeSchedule{venue: 0},
		Slippage: broker.FallbackBpsModel{OverrideBps: f64ptr(3), Liquidity: liq},
	})
	ctx := context.Background()
	if _, err := b.SubmitIntent(ctx, abi.Intent{Type: "market", Side: "buy", Symbol: "BTCUSDT", Quantity: 1}); err != nil {
		t.Fatalf("submit: %v", err)
	}
	fills, err := b.OnBar(ctx, abi.Candle{Open: 100, TS: 1})
	if err != nil {
		t.Fatalf("OnBar: %v", err)
	}
	approx(t, fills[0].Price, 100*(1+3.0/1e4), "override slippage fill price")
	if fills[0].SlippageBps != 3 {
		t.Fatalf("slippage bps=%v want 3", fills[0].SlippageBps)
	}
}

func TestSimulationBroker_LimitIntentRejected(t *testing.T) {
	b := broker.NewSimulationBroker(broker.Config{VenueID: uuid.New(), InstrumentID: uuid.New()})
	ctx := context.Background()
	_, err := b.SubmitIntent(ctx, abi.Intent{Type: "limit", Side: "buy", Symbol: "BTCUSDT", Quantity: 1, LimitPrice: 100})
	if !errors.Is(err, broker.ErrUnsupportedOrderType) {
		t.Fatalf("limit intent: got %v want ErrUnsupportedOrderType", err)
	}
	if b.PendingCount() != 0 {
		t.Fatalf("rejected intent must not be queued")
	}
	if _, err := b.SubmitIntent(ctx, abi.Intent{Type: "market", Side: "hold", Symbol: "BTCUSDT", Quantity: 1}); !errors.Is(err, abi.ErrInvalidIntent) {
		t.Fatalf("invalid intent: got %v want ErrInvalidIntent", err)
	}
	if _, err := b.OnBar(ctx, abi.Candle{Open: 0, TS: 1}); err == nil {
		t.Fatalf("invalid bar open should error")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := b.SubmitIntent(canceled, abi.Intent{Type: "market", Side: "buy", Symbol: "BTCUSDT", Quantity: 1}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled submit: %v", err)
	}
	if _, err := b.OnBar(canceled, abi.Candle{Open: 1, TS: 1}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled OnBar: %v", err)
	}
}

type staticBookSource struct {
	books map[string]*broker.OrderBook
}

func (s staticBookSource) Book(symbol string) *broker.OrderBook { return s.books[symbol] }

func TestWalkBook_VolumeWeightedPrice(t *testing.T) {
	book := &broker.OrderBook{
		Bids: []broker.PriceLevel{{Price: 99, Qty: 1}, {Price: 98, Qty: 2}},
		Asks: []broker.PriceLevel{{Price: 100, Qty: 1}, {Price: 101, Qty: 2}},
	}
	price, impact, ok := broker.WalkBook(book, abi.SideBuy, 2)
	if !ok {
		t.Fatalf("buy walk should succeed")
	}
	approx(t, price, 100.5, "buy vwap")
	approx(t, impact, 50, "buy impact bps")
	price, impact, ok = broker.WalkBook(book, abi.SideSell, 1.5)
	if !ok {
		t.Fatalf("sell walk should succeed")
	}
	approx(t, price, (99*1+98*0.5)/1.5, "sell vwap")
	approx(t, impact, (99-(99*1+98*0.5)/1.5)/99*1e4, "sell impact bps")
	if _, _, ok := broker.WalkBook(book, abi.SideBuy, 4); ok {
		t.Fatalf("insufficient ask depth should fail walk")
	}
	if _, _, ok := broker.WalkBook(nil, abi.SideBuy, 1); ok {
		t.Fatalf("nil book should fail walk")
	}
	if _, _, ok := broker.WalkBook(book, "hold", 1); ok {
		t.Fatalf("bad side should fail walk")
	}
}

func TestImpactModel_FillPriceWithFeeAndFallback(t *testing.T) {
	model := broker.ImpactModel{Source: staticBookSource{books: map[string]*broker.OrderBook{
		"BTCUSDT": {Asks: []broker.PriceLevel{{Price: 100, Qty: 1}, {Price: 101, Qty: 2}}},
	}}}
	price, unitFee, bps, usedBook, err := model.FillPrice("BTCUSDT", abi.SideBuy, 2, 95, 10, 5)
	if err != nil || !usedBook {
		t.Fatalf("book fill: used=%v err=%v", usedBook, err)
	}
	if model.Book("BTCUSDT") == nil || model.Book("UNKNOWN") != nil {
		t.Fatalf("ImpactModel.Book lookup mismatch")
	}
	if (&broker.ImpactModel{}).Book("BTCUSDT") != nil {
		t.Fatalf("nil source should return nil book")
	}
	approx(t, price, 100.5*(1+5.0/1e4), "book fill price with fee")
	approx(t, unitFee, 100.5*5.0/1e4, "book unit fee")
	approx(t, bps, 50, "realized impact bps")

	// Missing symbol -> fallback bps (SBOT-U-40).
	price, unitFee, bps, usedBook, err = model.FillPrice("ETHUSDT", abi.SideBuy, 2, 100, 10, 5)
	if err != nil || usedBook {
		t.Fatalf("fallback fill: used=%v err=%v", usedBook, err)
	}
	approx(t, price, 100*(1+10.0/1e4)*(1+5.0/1e4), "fallback buy price")
	approx(t, unitFee, 100*(1+10.0/1e4)*5.0/1e4, "fallback unit fee")
	approx(t, bps, 10, "fallback bps")

	// Insufficient depth -> fallback bps.
	price, _, bps, usedBook, err = model.FillPrice("BTCUSDT", abi.SideSell, 1, 100, 12, 0)
	if err != nil || usedBook {
		t.Fatalf("empty bid side should fall back: used=%v err=%v", usedBook, err)
	}
	approx(t, price, 100*(1-12.0/1e4), "fallback sell price")
	approx(t, bps, 12, "fallback sell bps")
}

func TestImpactModel_DeepBookImpactLEFallback(t *testing.T) {
	source := staticBookSource{books: map[string]*broker.OrderBook{}}
	const fallbackBps = 10.0
	for scenario := 0; scenario < 20; scenario++ {
		best := 100.0 + float64(scenario)*7.25
		step := 0.01 + float64(scenario%5)*0.02
		book := &broker.OrderBook{}
		for i := 0; i < 10; i++ {
			book.Asks = append(book.Asks, broker.PriceLevel{Price: best + step*float64(i), Qty: 1000})
			book.Bids = append(book.Bids, broker.PriceLevel{Price: best - step*float64(i), Qty: 1000})
		}
		source.books["BTCUSDT"] = book
		model := broker.ImpactModel{Source: source}
		for _, qty := range []float64{1, 10, 250, 1000, 2500} {
			for _, side := range []string{abi.SideBuy, abi.SideSell} {
				_, _, bps, usedBook, err := model.FillPrice("BTCUSDT", side, qty, best, fallbackBps, 5)
				if err != nil || !usedBook {
					t.Fatalf("scenario %d qty %v %s: used=%v err=%v", scenario, qty, side, usedBook, err)
				}
				if bps < 0 || bps > fallbackBps {
					t.Fatalf("scenario %d qty %v %s: impact %v bps exceeds fallback %v", scenario, qty, side, bps, fallbackBps)
				}
			}
		}
	}
}

func TestSimulationBroker_ImpactAndCancelIntent(t *testing.T) {
	venueID, instrumentID := uuid.New(), uuid.New()
	source := staticBookSource{books: map[string]*broker.OrderBook{
		"BTCUSDT": {
			Asks: []broker.PriceLevel{{Price: 100, Qty: 1}, {Price: 101, Qty: 5}},
			Bids: []broker.PriceLevel{{Price: 99, Qty: 5}},
		},
	}}
	impact := &broker.ImpactModel{Source: source}
	b := broker.NewSimulationBroker(broker.Config{
		VenueID: venueID, InstrumentID: instrumentID,
		Fees:     broker.MapFeeSchedule{venueID: 0},
		Slippage: broker.FallbackBpsModel{OverrideBps: f64ptr(25)},
		Impact:   impact,
	})
	ctx := context.Background()
	buy := abi.Intent{Type: "market", Side: "buy", Symbol: "BTCUSDT", Quantity: 2, ClientRef: "s-1"}
	other := abi.Intent{Type: "market", Side: "sell", Symbol: "BTCUSDT", Quantity: 1, ClientRef: "s-2"}
	if _, err := b.SubmitIntent(ctx, buy); err != nil {
		t.Fatalf("submit buy: %v", err)
	}
	if _, err := b.SubmitIntent(ctx, other); err != nil {
		t.Fatalf("submit sell: %v", err)
	}
	if !b.CancelIntent(ctx, "s-2") {
		t.Fatalf("cancel s-2 should succeed")
	}
	if b.CancelIntent(ctx, "s-2") || b.CancelIntent(ctx, "missing") {
		t.Fatalf("second cancel should return false")
	}
	if b.PendingCount() != 1 {
		t.Fatalf("pending=%d want 1", b.PendingCount())
	}
	fills, err := b.OnBar(ctx, abi.Candle{Open: 90, TS: 1})
	if err != nil || len(fills) != 1 {
		t.Fatalf("OnBar: fills=%d err=%v", len(fills), err)
	}
	approx(t, fills[0].Price, 100.5, "impact fill uses walk price (not bar open/fallback)")
	approx(t, fills[0].SlippageBps, 50, "impact slippage bps")
	if b.CancelIntent(ctx, "s-1") {
		t.Fatalf("filled intent cannot be canceled")
	}
}
