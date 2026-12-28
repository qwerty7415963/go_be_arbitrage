package wasm_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/tetratelabs/wazero"

	"github.com/qwerty7415963/go_be_arbitrage/internal/risk"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/abi"
	strategywasm "github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/wasm"
)

func TestRuntime_SMACross_MatchesExpectedIntents(t *testing.T) {
	h := newSmaHarness(t, nil).start()
	if got := h.session.SchemaVersion(); got != 1 {
		t.Fatalf("schema version=%d want 1", got)
	}
	h.runAll()
	got := h.broker.Intents()
	if len(got) != len(h.expected.Intents) {
		t.Fatalf("intent count=%d want %d", len(got), len(h.expected.Intents))
	}
	for i, want := range h.expected.Intents {
		if got[i] != want.Intent {
			t.Fatalf("intent %d mismatch:\ngot  %+v\nwant %+v", i, got[i], want.Intent)
		}
		if want.BarIndex < 0 || want.BarIndex >= len(h.dataset.Candles) {
			t.Fatalf("expected bar index %d out of range", want.BarIndex)
		}
		if ts := h.dataset.Candles[want.BarIndex].TS; ts != want.TS {
			t.Fatalf("expected ts %d != dataset bar ts %d", want.TS, ts)
		}
	}
	if h.evaluator.calls != len(h.expected.Intents) {
		t.Fatalf("risk evaluations=%d want %d", h.evaluator.calls, len(h.expected.Intents))
	}
	if len(h.session.IntentResults()) != 0 {
		t.Fatalf("accepted intents should not produce REJECT events: %+v", h.session.IntentResults())
	}
	if len(h.logs) == 0 || h.logs[0] != "sma_cross init" {
		t.Fatalf("expected init log, got %v", h.logs)
	}
	last := h.expected.Intents[len(h.expected.Intents)-1]
	barClose := h.dataset.Candles[last.BarIndex].C
	if h.evaluator.lastReq == nil {
		t.Fatalf("missing last risk request")
	}
	if h.evaluator.lastReq.Side != strings.ToUpper(last.Intent.Side) {
		t.Fatalf("risk side=%q", h.evaluator.lastReq.Side)
	}
	if h.evaluator.lastReq.Price != barClose {
		t.Fatalf("risk price=%v want bar close %v", h.evaluator.lastReq.Price, barClose)
	}
	if math.Abs(h.evaluator.lastReq.Notional-last.Intent.Quantity*barClose) > 1e-12 {
		t.Fatalf("risk notional=%v", h.evaluator.lastReq.Notional)
	}
	if h.evaluator.lastReq.TenantID != h.opts.Risk.TenantID || h.evaluator.lastReq.StrategyID != h.opts.Risk.StrategyID {
		t.Fatalf("risk request IDs not wired from RiskContext: %+v", h.evaluator.lastReq)
	}
}

func TestRuntime_RiskPass_SubmitsExactlyOnce(t *testing.T) {
	h := newSmaHarness(t, nil).start()
	h.runAll()
	if h.evaluator.calls != len(h.expected.Intents) {
		t.Fatalf("risk evaluations=%d want %d", h.evaluator.calls, len(h.expected.Intents))
	}
	if h.broker.Count() != len(h.expected.Intents) {
		t.Fatalf("SubmitIntent calls=%d want %d", h.broker.Count(), len(h.expected.Intents))
	}
}

func TestRuntime_RiskFail_RejectsWithoutBroker(t *testing.T) {
	h := newSmaHarness(t, func(_ *strategywasm.Options, rc *strategywasm.RiskContext) {
		rc.Balance = 0
	}).start()
	h.runAll()
	if h.broker.Count() != 0 {
		t.Fatalf("broker must not be called when risk fails, got %d calls", h.broker.Count())
	}
	if h.evaluator.calls != len(h.expected.Intents) {
		t.Fatalf("risk evaluations=%d want %d", h.evaluator.calls, len(h.expected.Intents))
	}
	results := h.session.IntentResults()
	if len(results) != len(h.expected.Intents) {
		t.Fatalf("intent results=%d want %d", len(results), len(h.expected.Intents))
	}
	for i, ev := range results {
		if ev.Type != "intent_result" || ev.Status != abi.IntentResultStatusReject {
			t.Fatalf("result %d: %+v", i, ev)
		}
		if int(ev.IntentID) != i+1 {
			t.Fatalf("result %d: intent_id=%d want %d", i, ev.IntentID, i+1)
		}
		if ev.ClientRef != h.expected.Intents[i].Intent.ClientRef {
			t.Fatalf("result %d: client_ref=%q want %q", i, ev.ClientRef, h.expected.Intents[i].Intent.ClientRef)
		}
		found := false
		for _, r := range ev.Reasons {
			if strings.Contains(r, "insufficient balance") {
				found = true
			}
		}
		if !found {
			t.Fatalf("result %d: reasons %v missing insufficient balance", i, ev.Reasons)
		}
	}
	state, err := h.session.SerializeState(context.Background())
	if err != nil {
		t.Fatalf("SerializeState: %v", err)
	}
	if len(state) != 25 {
		t.Fatalf("state len=%d want 25", len(state))
	}
	if got := int32(binary.LittleEndian.Uint32(state[16:20])); got != int32(len(h.expected.Intents)) {
		t.Fatalf("state intentSeq=%d want %d", got, len(h.expected.Intents))
	}
	if got := int32(binary.LittleEndian.Uint32(state[20:24])); got != int32(len(h.expected.Intents)) {
		t.Fatalf("state resultCount=%d want %d (on_intent_result callback not executed)", got, len(h.expected.Intents))
	}
}

func TestRuntime_KillSwitch_RejectsAll(t *testing.T) {
	h := newSmaHarness(t, nil)
	h.evaluator.engine.EnableKillSwitch("test kill switch")
	h.start()
	h.runAll()
	if h.broker.Count() != 0 {
		t.Fatalf("broker called %d times under kill switch", h.broker.Count())
	}
	results := h.session.IntentResults()
	if len(results) != len(h.expected.Intents) {
		t.Fatalf("intent results=%d want %d", len(results), len(h.expected.Intents))
	}
	for i, ev := range results {
		if ev.Status != abi.IntentResultStatusReject {
			t.Fatalf("result %d status=%q", i, ev.Status)
		}
		found := false
		for _, r := range ev.Reasons {
			if strings.Contains(r, "kill switch is active") {
				found = true
			}
		}
		if !found {
			t.Fatalf("result %d reasons=%v missing kill switch", i, ev.Reasons)
		}
	}
	state, err := h.session.SerializeState(context.Background())
	if err != nil {
		t.Fatalf("SerializeState: %v", err)
	}
	if got := int32(binary.LittleEndian.Uint32(state[20:24])); got != int32(len(h.expected.Intents)) {
		t.Fatalf("state resultCount=%d want %d", got, len(h.expected.Intents))
	}
}

func TestRuntime_WarmupDropsIntents(t *testing.T) {
	h := newSmaHarness(t, func(o *strategywasm.Options, _ *strategywasm.RiskContext) {
		o.Warmup = true
	}).start()
	if !h.session.IsWarmup() {
		t.Fatalf("expected warmup active")
	}
	h.runAll()
	if h.broker.Count() != 0 {
		t.Fatalf("warmup dropped intents must not reach broker: %d calls", h.broker.Count())
	}
	if h.evaluator.calls != 0 {
		t.Fatalf("warmup dropped intents must not reach risk: %d calls", h.evaluator.calls)
	}
	if len(h.session.IntentResults()) != 0 {
		t.Fatalf("warmup drop must not deliver callbacks: %+v", h.session.IntentResults())
	}
	state, err := h.session.SerializeState(context.Background())
	if err != nil {
		t.Fatalf("SerializeState: %v", err)
	}
	if got := int32(binary.LittleEndian.Uint32(state[16:20])); got != 0 {
		t.Fatalf("strategy intentSeq=%d want 0 after dropped intents", got)
	}
	if got := int32(binary.LittleEndian.Uint32(state[20:24])); got != 0 {
		t.Fatalf("strategy resultCount=%d want 0", got)
	}
	h.session.SetWarmup(false)
	if h.session.IsWarmup() {
		t.Fatalf("SetWarmup(false) did not clear warmup")
	}
}

func TestRuntime_ABIImportSurface_NoBrokerAccess(t *testing.T) {
	allowed := map[string]bool{}
	for _, name := range abi.HostImportNames() {
		allowed[name] = true
	}
	want := []string{
		"abort", "account_balance", "account_equity", "account_leverage",
		"book_ask", "book_ask_qty", "book_bid", "book_bid_qty", "book_depth", "book_imbalance",
		"cancel_intent", "candles_count", "close_position", "cvd", "emit_intent",
		"funding_rate", "get_candles", "get_param", "get_tape",
		"ind_atr", "ind_bollinger", "ind_ema", "ind_macd", "ind_rsi", "ind_sma",
		"log", "mark_price", "now_ms", "open_interest",
		"position_avg_price", "position_qty", "position_unrealized_pnl", "tape_count",
	}
	if len(abi.HostImportNames()) != len(want) {
		t.Fatalf("allowlist=%v want %v", abi.HostImportNames(), want)
	}
	for i, name := range want {
		if abi.HostImportNames()[i] != name {
			t.Fatalf("allowlist=%v want %v", abi.HostImportNames(), want)
		}
	}
	forbidden := []string{"broker", "submit", "withdraw", "transfer"}
	for name := range allowed {
		lower := strings.ToLower(name)
		for _, bad := range forbidden {
			if strings.Contains(lower, bad) {
				t.Fatalf("host import %q contains forbidden broker-ish token %q", name, bad)
			}
		}
	}
	ctx := context.Background()
	rt := wazero.NewRuntime(ctx)
	defer func() { _ = rt.Close(ctx) }()
	compiled, err := rt.CompileModule(ctx, readTestdata(t, "sma_cross.wasm"))
	if err != nil {
		t.Fatalf("CompileModule: %v", err)
	}
	imports := compiled.ImportedFunctions()
	if len(imports) == 0 {
		t.Fatalf("sma_cross.wasm should import host functions")
	}
	for _, def := range imports {
		modName, name, isImport := def.Import()
		if !isImport {
			continue
		}
		if modName != abi.HostModule {
			t.Fatalf("unexpected import module %q for %q", modName, name)
		}
		if !allowed[name] {
			t.Fatalf("wasm imports %q which is not in the P1 allowlist", name)
		}
	}
}

func TestRuntime_MemoryLimit_OOMAbortsGracefully(t *testing.T) {
	sess, rec, _ := newCustomSession(t, "oom.wasm", nil)
	err := sess.OnBar(context.Background(), "BTCUSDT", "1h", 1700000000000)
	if err == nil {
		t.Fatalf("expected OOM/trap error")
	}
	if !errors.Is(err, strategywasm.ErrExecution) && !errors.Is(err, strategywasm.ErrWatchdogTimeout) && !errors.Is(err, strategywasm.ErrMemoryLimit) {
		t.Fatalf("unexpected error type: %v", err)
	}
	if rec.Count() != 0 {
		t.Fatalf("broker called on OOM: %d", rec.Count())
	}
	err2 := sess.OnBar(context.Background(), "BTCUSDT", "1h", 1700000000000)
	if !errors.Is(err2, strategywasm.ErrSessionAborted) {
		t.Fatalf("session should be aborted after OOM, got %v", err2)
	}
}

func TestRuntime_Watchdog_InterruptsRunawayLoop(t *testing.T) {
	sess, _, _ := newCustomSession(t, "spin.wasm", func(o *strategywasm.Options) {
		o.CallTimeout = 50 * time.Millisecond
	})
	start := time.Now()
	err := sess.OnBar(context.Background(), "BTCUSDT", "1h", 1700000000000)
	elapsed := time.Since(start)
	if !errors.Is(err, strategywasm.ErrWatchdogTimeout) {
		t.Fatalf("expected ErrWatchdogTimeout, got %v", err)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("watchdog took too long: %s", elapsed)
	}
	if err2 := sess.OnBar(context.Background(), "BTCUSDT", "1h", 1700000000000); !errors.Is(err2, strategywasm.ErrSessionAborted) {
		t.Fatalf("session should be aborted after watchdog timeout, got %v", err2)
	}
}

func TestRuntime_NowMS_AndGetCandlesPurity_Probe(t *testing.T) {
	dataset := loadDataset(t)
	provider := &advancingCandles{
		key:    strategywasm.CandleKey{Symbol: dataset.Symbol, Timeframe: dataset.Timeframe},
		series: dataset.abiCandles(),
	}
	provider.setPrefix(len(dataset.Candles))

	engine := risk.NewEngine(risk.DefaultRiskConfig())
	eval := &countingEvaluator{engine: engine}
	rec := &recordingBroker{}
	clock := int64(1112223334445)
	opts := strategywasm.Options{
		Clock:   func() int64 { return clock },
		Candles: provider,
		Risk:    approvingRiskContext(eval),
		Broker:  rec,
	}
	sess, err := strategywasm.NewSession(context.Background(), readTestdata(t, "probe.wasm"), opts)
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer func() { _ = sess.Close(context.Background()) }()

	lastBarTS := dataset.Candles[len(dataset.Candles)-1].TS
	if err := sess.OnBar(context.Background(), dataset.Symbol, dataset.Timeframe, lastBarTS); err != nil {
		t.Fatalf("OnBar: %v", err)
	}
	size, err := sess.StateSize(context.Background())
	if err != nil || size != 32 {
		t.Fatalf("StateSize=%d err=%v want 32", size, err)
	}
	state1, err := sess.SerializeState(context.Background())
	if err != nil || len(state1) != 32 {
		t.Fatalf("SerializeState len=%d err=%v", len(state1), err)
	}
	if got := int64(binary.LittleEndian.Uint64(state1[0:8])); got != clock {
		t.Fatalf("now_ms returned %d want injected clock %d", got, clock)
	}
	if now := time.Now().UnixMilli(); clock == now || math.Abs(float64(clock-now)) < 1e9 {
		t.Fatalf("test clock suspiciously close to wall clock")
	}
	if got := int32(binary.LittleEndian.Uint32(state1[8:12])); got != int32(len(dataset.Candles)) {
		t.Fatalf("candles_count=%d want %d", got, len(dataset.Candles))
	}
	lastClose := dataset.Candles[len(dataset.Candles)-1].C
	closeA := math.Float64frombits(binary.LittleEndian.Uint64(state1[16:24]))
	closeB := math.Float64frombits(binary.LittleEndian.Uint64(state1[24:32]))
	if closeA != lastClose || closeB != lastClose {
		t.Fatalf("get_candles closes: A=%v B=%v want %v", closeA, closeB, lastClose)
	}

	if err := sess.OnBar(context.Background(), dataset.Symbol, dataset.Timeframe, lastBarTS); err != nil {
		t.Fatalf("second OnBar: %v", err)
	}
	state2, err := sess.SerializeState(context.Background())
	if err != nil {
		t.Fatalf("SerializeState second: %v", err)
	}
	if !bytes.Equal(state1, state2) {
		t.Fatalf("host reads are not pure: repeated bar produced different state")
	}

	clock = 999888777666
	if err := sess.OnBar(context.Background(), dataset.Symbol, dataset.Timeframe, lastBarTS); err != nil {
		t.Fatalf("third OnBar: %v", err)
	}
	state3, err := sess.SerializeState(context.Background())
	if err != nil {
		t.Fatalf("SerializeState third: %v", err)
	}
	if got := int64(binary.LittleEndian.Uint64(state3[0:8])); got != clock {
		t.Fatalf("now_ms after clock change=%d want %d", got, clock)
	}
	if got := math.Float64frombits(binary.LittleEndian.Uint64(state3[16:24])); got != lastClose {
		t.Fatalf("close after repeat=%v want %v", got, lastClose)
	}
}

func TestRuntime_Determinism_TwoRunsIdentical(t *testing.T) {
	run := func() ([]byte, []byte, int) {
		h := newSmaHarness(t, nil).start()
		h.runAll()
		intents := h.broker.Intents()
		raw, err := json.Marshal(intents)
		if err != nil {
			t.Fatalf("marshal intents: %v", err)
		}
		state, err := h.session.SerializeState(context.Background())
		if err != nil {
			t.Fatalf("SerializeState: %v", err)
		}
		h.close()
		return raw, state, len(intents)
	}
	raw1, state1, n1 := run()
	raw2, state2, n2 := run()
	if n1 == 0 || n1 != n2 {
		t.Fatalf("intent counts: %d vs %d", n1, n2)
	}
	if !bytes.Equal(raw1, raw2) {
		t.Fatalf("intent sequences differ:\n%s\n%s", raw1, raw2)
	}
	if !bytes.Equal(state1, state2) {
		t.Fatalf("final states differ between identical runs")
	}
}

func TestRuntime_StateRoundtrip_SerializeRestore(t *testing.T) {
	ctx := context.Background()
	split := 85
	a := newSmaHarness(t, nil).start()
	for i := 0; i <= split; i++ {
		if err := a.runBar(i); err != nil {
			t.Fatalf("session A bar %d: %v", i, err)
		}
	}
	beforeCount := a.broker.Count()
	stateA, err := a.session.SerializeState(ctx)
	if err != nil {
		t.Fatalf("session A serialize: %v", err)
	}
	for i := split + 1; i < len(a.dataset.Candles); i++ {
		if err := a.runBar(i); err != nil {
			t.Fatalf("session A bar %d: %v", i, err)
		}
	}
	allA := a.broker.Intents()
	contA := allA[beforeCount:]
	if len(contA) == 0 {
		t.Fatalf("expected continuation intents after split %d", split)
	}
	stateAEnd, err := a.session.SerializeState(ctx)
	if err != nil {
		t.Fatalf("session A end serialize: %v", err)
	}

	b := newSmaHarness(t, nil).start()
	if err := b.session.RestoreState(ctx, stateA); err != nil {
		t.Fatalf("session B restore: %v", err)
	}
	for i := split + 1; i < len(b.dataset.Candles); i++ {
		if err := b.runBar(i); err != nil {
			t.Fatalf("session B bar %d: %v", i, err)
		}
	}
	contB := b.broker.Intents()
	if len(contB) != len(contA) {
		t.Fatalf("continuation length: %d vs %d", len(contB), len(contA))
	}
	for i := range contA {
		if contB[i] != contA[i] {
			t.Fatalf("continuation intent %d mismatch: %+v vs %+v", i, contB[i], contA[i])
		}
	}
	stateBEnd, err := b.session.SerializeState(ctx)
	if err != nil {
		t.Fatalf("session B end serialize: %v", err)
	}
	if !bytes.Equal(stateAEnd, stateBEnd) {
		t.Fatalf("end state mismatch after restore")
	}
}

func TestRuntime_GetParam_OverridesQuantity(t *testing.T) {
	h := newSmaHarness(t, func(o *strategywasm.Options, _ *strategywasm.RiskContext) {
		o.Params = map[string]float64{"qty": 0.25}
	}).start()
	h.runAll()
	intents := h.broker.Intents()
	if len(intents) != len(h.expected.Intents) {
		t.Fatalf("intent count=%d want %d", len(intents), len(h.expected.Intents))
	}
	for i, intent := range intents {
		if intent.Quantity != 0.25 {
			t.Fatalf("intent %d quantity=%v want 0.25", i, intent.Quantity)
		}
	}
	h2 := newSmaHarness(t, func(o *strategywasm.Options, _ *strategywasm.RiskContext) {
		o.Params = map[string]float64{}
	}).start()
	h2.runAll()
	for i, intent := range h2.broker.Intents() {
		if intent.Quantity != 0.1 {
			t.Fatalf("default intent %d quantity=%v want 0.1", i, intent.Quantity)
		}
	}
}

func TestRuntime_BrokerReject_DeliversRejectEvent(t *testing.T) {
	h := newSmaHarness(t, nil)
	h.broker.reject = true
	h.broker.rejectReason = "sim broker said no"
	h.start()
	h.runAll()
	if h.broker.Count() != len(h.expected.Intents) {
		t.Fatalf("broker submit calls=%d want %d", h.broker.Count(), len(h.expected.Intents))
	}
	results := h.session.IntentResults()
	if len(results) != len(h.expected.Intents) {
		t.Fatalf("results=%d want %d", len(results), len(h.expected.Intents))
	}
	for i, ev := range results {
		if ev.Status != abi.IntentResultStatusReject {
			t.Fatalf("result %d status=%q", i, ev.Status)
		}
		if len(ev.Reasons) == 0 || !strings.Contains(ev.Reasons[0], "sim broker said no") {
			t.Fatalf("result %d reasons=%v", i, ev.Reasons)
		}
	}
	state, err := h.session.SerializeState(context.Background())
	if err != nil {
		t.Fatalf("SerializeState: %v", err)
	}
	if got := int32(binary.LittleEndian.Uint32(state[20:24])); got != int32(len(h.expected.Intents)) {
		t.Fatalf("resultCount=%d want %d", got, len(h.expected.Intents))
	}
}

func TestRuntime_NewSession_OptionAndModuleErrors(t *testing.T) {
	ctx := context.Background()
	engine := risk.NewEngine(risk.DefaultRiskConfig())
	eval := &countingEvaluator{engine: engine}
	validOpts := func() strategywasm.Options {
		return strategywasm.Options{
			Clock:  func() int64 { return 0 },
			Risk:   approvingRiskContext(eval),
			Broker: &recordingBroker{},
		}
	}
	wasmBytes := readTestdata(t, "sma_cross.wasm")

	opts := validOpts()
	opts.Clock = nil
	if _, err := strategywasm.NewSession(ctx, wasmBytes, opts); !errors.Is(err, strategywasm.ErrClockRequired) {
		t.Fatalf("missing clock: %v", err)
	}
	opts = validOpts()
	opts.Risk = nil
	if _, err := strategywasm.NewSession(ctx, wasmBytes, opts); !errors.Is(err, strategywasm.ErrRiskGateRequired) {
		t.Fatalf("missing risk: %v", err)
	}
	opts = validOpts()
	opts.Risk.Evaluator = nil
	if _, err := strategywasm.NewSession(ctx, wasmBytes, opts); !errors.Is(err, strategywasm.ErrRiskGateRequired) {
		t.Fatalf("missing risk evaluator: %v", err)
	}
	opts = validOpts()
	opts.Broker = nil
	if _, err := strategywasm.NewSession(ctx, wasmBytes, opts); !errors.Is(err, strategywasm.ErrBrokerRequired) {
		t.Fatalf("missing broker: %v", err)
	}
	opts = validOpts()
	opts.MemoryLimitPages = abi.MaxMemoryPages + 1
	if _, err := strategywasm.NewSession(ctx, wasmBytes, opts); !errors.Is(err, strategywasm.ErrInvalidOption) {
		t.Fatalf("memory cap above 64 MiB: %v", err)
	}
	if _, err := strategywasm.NewSession(ctx, nil, validOpts()); !errors.Is(err, strategywasm.ErrInvalidWasm) {
		t.Fatalf("empty wasm: %v", err)
	}
	if _, err := strategywasm.NewSession(ctx, []byte("not-wasm"), validOpts()); err == nil {
		t.Fatalf("garbage wasm should fail instantiate")
	}
	emptyModule := []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00}
	if _, err := strategywasm.NewSession(ctx, emptyModule, validOpts()); !errors.Is(err, strategywasm.ErrMissingExport) {
		t.Fatalf("empty module missing exports: %v", err)
	}
}

func TestProbeSchemaVersion(t *testing.T) {
	ctx := context.Background()
	for _, name := range []string{"sma_cross.wasm", "oom.wasm", "probe.wasm", "spin.wasm"} {
		v, err := strategywasm.ProbeSchemaVersion(ctx, readTestdata(t, name))
		if err != nil {
			t.Fatalf("ProbeSchemaVersion(%s): %v", name, err)
		}
		if v != 1 {
			t.Fatalf("ProbeSchemaVersion(%s)=%d want 1", name, v)
		}
	}
	if _, err := strategywasm.ProbeSchemaVersion(ctx, nil); !errors.Is(err, strategywasm.ErrInvalidWasm) {
		t.Fatalf("empty wasm: %v", err)
	}
	if _, err := strategywasm.ProbeSchemaVersion(ctx, []byte("junk")); err == nil {
		t.Fatalf("junk wasm should fail")
	}
	emptyModule := []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00}
	if _, err := strategywasm.ProbeSchemaVersion(ctx, emptyModule); !errors.Is(err, strategywasm.ErrMissingExport) {
		t.Fatalf("empty module: %v", err)
	}
}
