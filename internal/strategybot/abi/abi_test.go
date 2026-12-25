package abi_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"testing"

	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/abi"
)

func checkF64(t *testing.T, got []byte, want float64) {
	t.Helper()
	if len(got) != 8 {
		t.Fatalf("expected 8 bytes, got %d", len(got))
	}
	if v := math.Float64frombits(binary.LittleEndian.Uint64(got)); math.Float64bits(v) != math.Float64bits(want) {
		t.Fatalf("f64 mismatch: got %v, want %v", v, want)
	}
}

func TestCandle_EncodeDecode_Roundtrip(t *testing.T) {
	c := abi.Candle{Open: 100.5, High: 101.25, Low: 99.75, Close: 100.125, Volume: 42.5, TS: 1700000000123}
	buf := make([]byte, abi.CandleSize)
	if err := abi.EncodeCandle(buf, c); err != nil {
		t.Fatalf("EncodeCandle: %v", err)
	}
	if len(buf) != 48 {
		t.Fatalf("CandleSize should be 48, got %d", len(buf))
	}
	checkF64(t, buf[0:8], c.Open)
	checkF64(t, buf[8:16], c.High)
	checkF64(t, buf[16:24], c.Low)
	checkF64(t, buf[24:32], c.Close)
	checkF64(t, buf[32:40], c.Volume)
	if ts := int64(binary.LittleEndian.Uint64(buf[40:48])); ts != c.TS {
		t.Fatalf("ts offset mismatch: got %d want %d", ts, c.TS)
	}
	got, err := abi.DecodeCandle(buf)
	if err != nil {
		t.Fatalf("DecodeCandle: %v", err)
	}
	if got != c {
		t.Fatalf("roundtrip mismatch: got %+v want %+v", got, c)
	}
	again := make([]byte, abi.CandleSize)
	if err := abi.EncodeCandle(again, got); err != nil {
		t.Fatalf("re-encode: %v", err)
	}
	if !bytes.Equal(buf, again) {
		t.Fatalf("re-encoded bytes differ")
	}
}

func TestCandle_DecodePackedBuffer(t *testing.T) {
	buf := make([]byte, 48)
	binary.LittleEndian.PutUint64(buf[0:8], math.Float64bits(1.5))
	binary.LittleEndian.PutUint64(buf[8:16], math.Float64bits(2.5))
	binary.LittleEndian.PutUint64(buf[16:24], math.Float64bits(0.5))
	binary.LittleEndian.PutUint64(buf[24:32], math.Float64bits(2.0))
	binary.LittleEndian.PutUint64(buf[32:40], math.Float64bits(1234.5))
	binary.LittleEndian.PutUint64(buf[40:48], uint64(1700000000000))
	got, err := abi.DecodeCandle(buf)
	if err != nil {
		t.Fatalf("DecodeCandle: %v", err)
	}
	want := abi.Candle{Open: 1.5, High: 2.5, Low: 0.5, Close: 2.0, Volume: 1234.5, TS: 1700000000000}
	if got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}
}

func TestCandle_ShortBufferErrors(t *testing.T) {
	if err := abi.EncodeCandle(make([]byte, 47), abi.Candle{}); !errors.Is(err, abi.ErrShortBuffer) {
		t.Fatalf("EncodeCandle short buffer: %v", err)
	}
	if _, err := abi.DecodeCandle(make([]byte, 47)); !errors.Is(err, abi.ErrShortBuffer) {
		t.Fatalf("DecodeCandle short buffer: %v", err)
	}
	if _, err := abi.DecodeCandles(make([]byte, 50)); !errors.Is(err, abi.ErrInvalidRange) {
		t.Fatalf("DecodeCandles non-multiple: %v", err)
	}
}

func TestCandle_BulkEncodeDecode(t *testing.T) {
	candles := []abi.Candle{
		{Open: 1, High: 2, Low: 0.5, Close: 1.5, Volume: 10, TS: 1000},
		{Open: 1.5, High: 3, Low: 1, Close: 2.5, Volume: 20, TS: 2000},
		{Open: 2.5, High: 4, Low: 2, Close: 3.5, Volume: 30, TS: 3000},
	}
	raw := abi.EncodeCandles(candles)
	if len(raw) != len(candles)*abi.CandleSize {
		t.Fatalf("encoded length %d", len(raw))
	}
	decoded, err := abi.DecodeCandles(raw)
	if err != nil {
		t.Fatalf("DecodeCandles: %v", err)
	}
	if len(decoded) != len(candles) {
		t.Fatalf("decoded %d candles", len(decoded))
	}
	for i := range candles {
		if decoded[i] != candles[i] {
			t.Fatalf("candle %d mismatch: %+v vs %+v", i, decoded[i], candles[i])
		}
	}
}

func TestGetCandles_BulkWriteAndBounds(t *testing.T) {
	series := []abi.Candle{
		{Close: 1, TS: 1}, {Close: 2, TS: 2}, {Close: 3, TS: 3}, {Close: 4, TS: 4}, {Close: 5, TS: 5},
	}
	out := make([]byte, 10*abi.CandleSize)
	n, err := abi.GetCandles(series, 1, 10, out)
	if err != nil {
		t.Fatalf("GetCandles: %v", err)
	}
	if n != 4 {
		t.Fatalf("clamped count: got %d want 4", n)
	}
	decoded, err := abi.DecodeCandles(out[:n*abi.CandleSize])
	if err != nil {
		t.Fatalf("decode output: %v", err)
	}
	for i := 0; i < n; i++ {
		if decoded[i] != series[1+i] {
			t.Fatalf("written candle %d mismatch: %+v vs %+v", i, decoded[i], series[1+i])
		}
	}
	n, err = abi.GetCandles(series, 0, 3, out)
	if err != nil || n != 3 {
		t.Fatalf("in-range bulk write: n=%d err=%v", n, err)
	}
	n, err = abi.GetCandles(series, 5, 2, out)
	if err != nil || n != 0 {
		t.Fatalf("from==len should write 0: n=%d err=%v", n, err)
	}
	if _, err := abi.GetCandles(series, 0, 3, make([]byte, 2*abi.CandleSize)); !errors.Is(err, abi.ErrShortBuffer) {
		t.Fatalf("short output buffer: %v", err)
	}
	if _, err := abi.GetCandles(series, -1, 1, out); !errors.Is(err, abi.ErrInvalidRange) {
		t.Fatalf("negative from: %v", err)
	}
	if _, err := abi.GetCandles(series, 0, -1, out); !errors.Is(err, abi.ErrInvalidRange) {
		t.Fatalf("negative count: %v", err)
	}
}

func TestTape_EncodeDecode_Roundtrip(t *testing.T) {
	tape := abi.Tape{Price: 101.5, Qty: 2.25, TS: 1700000000456, Side: 1, Aggressor: -1}
	buf := make([]byte, abi.TapeSize)
	if err := abi.EncodeTape(buf, tape); err != nil {
		t.Fatalf("EncodeTape: %v", err)
	}
	if len(buf) != 40 {
		t.Fatalf("TapeSize should be 40, got %d", len(buf))
	}
	checkF64(t, buf[0:8], tape.Price)
	checkF64(t, buf[8:16], tape.Qty)
	if ts := int64(binary.LittleEndian.Uint64(buf[16:24])); ts != tape.TS {
		t.Fatalf("ts: got %d want %d", ts, tape.TS)
	}
	if side := int32(binary.LittleEndian.Uint32(buf[24:28])); side != 1 {
		t.Fatalf("side: %d", side)
	}
	if agg := int32(binary.LittleEndian.Uint32(buf[28:32])); agg != -1 {
		t.Fatalf("aggressor: %d", agg)
	}
	if !bytes.Equal(buf[32:40], make([]byte, 8)) {
		t.Fatalf("padding must be zero")
	}
	got, err := abi.DecodeTape(buf)
	if err != nil {
		t.Fatalf("DecodeTape: %v", err)
	}
	if got != tape {
		t.Fatalf("roundtrip mismatch: %+v vs %+v", got, tape)
	}
	if err := abi.EncodeTape(make([]byte, 39), tape); !errors.Is(err, abi.ErrShortBuffer) {
		t.Fatalf("EncodeTape short: %v", err)
	}
	if _, err := abi.DecodeTape(make([]byte, 39)); !errors.Is(err, abi.ErrShortBuffer) {
		t.Fatalf("DecodeTape short: %v", err)
	}
}

func TestString_UTF8Roundtrip(t *testing.T) {
	sym := "BTC/€USDT-日本"
	dst := make([]byte, abi.StringByteLength(sym))
	n, err := abi.WriteString(dst, sym)
	if err != nil {
		t.Fatalf("WriteString: %v", err)
	}
	if n != len([]byte(sym)) || n != len(sym) {
		t.Fatalf("byte length mismatch: n=%d", n)
	}
	if !bytes.Equal(dst, abi.EncodeString(sym)) {
		t.Fatalf("encoded bytes mismatch")
	}
	got, err := abi.ReadString(dst, 0, uint32(n))
	if err != nil {
		t.Fatalf("ReadString: %v", err)
	}
	if got != sym || len(got) != len(sym) {
		t.Fatalf("roundtrip mismatch: %q len=%d", got, len(got))
	}
	if _, err := abi.WriteString(make([]byte, n-1), sym); !errors.Is(err, abi.ErrShortBuffer) {
		t.Fatalf("short dst: %v", err)
	}
	if _, err := abi.ReadString(dst, 0, uint32(n+1)); !errors.Is(err, abi.ErrOutOfBounds) {
		t.Fatalf("read out of bounds: %v", err)
	}
	if _, err := abi.ReadString(dst, uint32(n), 1); !errors.Is(err, abi.ErrOutOfBounds) {
		t.Fatalf("read at end out of bounds: %v", err)
	}
	bad := []byte{0xff, 0xfe}
	if _, err := abi.ReadString(bad, 0, 2); !errors.Is(err, abi.ErrInvalidUTF8) {
		t.Fatalf("invalid utf-8 should fail: %v", err)
	}
	if got, err := abi.ReadString(dst, 0, 0); err != nil || got != "" {
		t.Fatalf("empty string read: %q err=%v", got, err)
	}
	if b := abi.EncodeString(""); len(b) != 0 {
		t.Fatalf("empty encode should be 0 bytes")
	}
}

func TestIntent_ParseValid(t *testing.T) {
	raw := []byte(`{"type":"market","side":"buy","symbol":"BTCUSDT","quantity":0.1,"limit_price":0,"client_ref":"s-1"}`)
	got, err := abi.ParseIntent(raw)
	if err != nil {
		t.Fatalf("ParseIntent: %v", err)
	}
	want := abi.Intent{Type: "market", Side: "buy", Symbol: "BTCUSDT", Quantity: 0.1, LimitPrice: 0, ClientRef: "s-1"}
	if got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}
	if err := got.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	marshaled, err := abi.MarshalIntent(got)
	if err != nil {
		t.Fatalf("MarshalIntent: %v", err)
	}
	again, err := abi.ParseIntent(marshaled)
	if err != nil || again != got {
		t.Fatalf("marshal roundtrip: %+v err=%v", again, err)
	}
	limit, err := abi.ParseIntent([]byte(`{"type":"limit","side":"sell","symbol":"ETHUSDT","quantity":2.5,"limit_price":3100.5}`))
	if err != nil {
		t.Fatalf("limit parse: %v", err)
	}
	if limit.Type != "limit" || limit.Side != "sell" || limit.LimitPrice != 3100.5 || limit.ClientRef != "" {
		t.Fatalf("limit intent mismatch: %+v", limit)
	}
	if _, err := abi.MarshalIntent(abi.Intent{Type: "market"}); !errors.Is(err, abi.ErrInvalidIntent) {
		t.Fatalf("MarshalIntent invalid should fail: %v", err)
	}
}

func TestIntent_ParseInvalid(t *testing.T) {
	cases := []struct {
		name string
		raw  []byte
	}{
		{"invalid json", []byte(`{not json`)},
		{"bad side", []byte(`{"type":"market","side":"BUY","symbol":"BTCUSDT","quantity":1,"limit_price":0}`)},
		{"bad side hold", []byte(`{"type":"market","side":"hold","symbol":"BTCUSDT","quantity":1,"limit_price":0}`)},
		{"bad type", []byte(`{"type":"stop","side":"buy","symbol":"BTCUSDT","quantity":1,"limit_price":0}`)},
		{"unknown field", []byte(`{"type":"market","side":"buy","symbol":"BTCUSDT","quantity":1,"limit_price":0,"leverage":5}`)},
		{"trailing data", []byte(`{"type":"market","side":"buy","symbol":"BTCUSDT","quantity":1,"limit_price":0}{}`)},
		{"empty symbol", []byte(`{"type":"market","side":"buy","symbol":"","quantity":1,"limit_price":0}`)},
		{"zero quantity", []byte(`{"type":"market","side":"buy","symbol":"BTCUSDT","quantity":0,"limit_price":0}`)},
		{"negative quantity", []byte(`{"type":"market","side":"buy","symbol":"BTCUSDT","quantity":-1,"limit_price":0}`)},
		{"negative limit price", []byte(`{"type":"limit","side":"buy","symbol":"BTCUSDT","quantity":1,"limit_price":-5}`)},
		{"limit without price", []byte(`{"type":"limit","side":"buy","symbol":"BTCUSDT","quantity":1,"limit_price":0}`)},
		{"invalid utf8", []byte("{\"type\":\"market\",\"side\":\"buy\",\"symbol\":\"BTC\xff\",\"quantity\":1,\"limit_price\":0}")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := abi.ParseIntent(tc.raw)
			if err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
			if !errors.Is(err, abi.ErrInvalidIntent) {
				t.Fatalf("expected ErrInvalidIntent, got %v", err)
			}
		})
	}
}

func TestIntent_ValidateDirect(t *testing.T) {
	valid := abi.Intent{Type: "market", Side: "sell", Symbol: "BTCUSDT", Quantity: 1}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid intent rejected: %v", err)
	}
	bad := []abi.Intent{
		{Type: "market", Side: "sell", Symbol: "BTCUSDT", Quantity: math.NaN()},
		{Type: "market", Side: "sell", Symbol: "BTCUSDT", Quantity: math.Inf(1)},
		{Type: "market", Side: "sell", Symbol: "BTCUSDT", Quantity: 1, LimitPrice: math.Inf(1)},
		{Type: "limit", Side: "sell", Symbol: "BTCUSDT", Quantity: 1},
	}
	for i, intent := range bad {
		if err := intent.Validate(); !errors.Is(err, abi.ErrInvalidIntent) {
			t.Fatalf("case %d: expected ErrInvalidIntent, got %v", i, err)
		}
	}
}

func TestIntentResult_Marshal(t *testing.T) {
	raw, err := abi.MarshalIntentResult(abi.IntentResultEvent{
		IntentID: 3, Status: abi.IntentResultStatusReject, Reasons: []string{"insufficient balance"}, ClientRef: "s-1",
	})
	if err != nil {
		t.Fatalf("MarshalIntentResult: %v", err)
	}
	want := `{"type":"intent_result","intent_id":3,"status":"REJECT","reasons":["insufficient balance"],"client_ref":"s-1"}`
	if string(raw) != want {
		t.Fatalf("event json mismatch:\ngot  %s\nwant %s", raw, want)
	}
	raw, err = abi.MarshalIntentResult(abi.IntentResultEvent{IntentID: 1, Status: abi.IntentResultStatusAccept, Type: "intent_result"})
	if err != nil || string(raw) != `{"type":"intent_result","intent_id":1,"status":"ACCEPT"}` {
		t.Fatalf("minimal event: %s err=%v", raw, err)
	}
}

func TestHostImportNames_Allowlist(t *testing.T) {
	want := []string{
		"abort", "account_balance", "account_equity", "account_leverage",
		"book_ask", "book_ask_qty", "book_bid", "book_bid_qty", "book_depth", "book_imbalance",
		"cancel_intent", "candles_count", "close_position", "cvd", "emit_intent",
		"funding_rate", "get_candles", "get_param", "get_tape",
		"ind_atr", "ind_bollinger", "ind_ema", "ind_macd", "ind_rsi", "ind_sma",
		"log", "mark_price", "now_ms", "open_interest",
		"position_avg_price", "position_qty", "position_unrealized_pnl", "tape_count",
	}
	got := abi.HostImportNames()
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("import %d: got %q want %q", i, got[i], want[i])
		}
	}
}
