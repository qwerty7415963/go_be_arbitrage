package indicators_test

import (
	"context"
	"encoding/binary"
	"math"
	"os"
	"testing"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"

	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/indicators"
)

func TestSMA_KnownValues(t *testing.T) {
	got := indicators.SMA([]float64{1, 2, 3, 4, 5}, 3)
	want := []float64{0, 0, 2, 3, 4}
	assertSlice(t, "SMA", got, want, 0)
	if z := indicators.SMA([]float64{1, 2}, 5); len(z) != 2 || z[0] != 0 || z[1] != 0 {
		t.Fatalf("short series should be zeros: %v", z)
	}
	if z := indicators.SMA([]float64{1, 2, 3}, 0); z[2] != 0 {
		t.Fatalf("zero period should be zeros: %v", z)
	}
}

func TestEMA_KnownValues(t *testing.T) {
	got := indicators.EMA([]float64{1, 2, 3, 4, 5}, 3)
	want := []float64{0, 0, 2, 3, 4}
	assertSlice(t, "EMA", got, want, 1e-12)
}

func TestRSI_KnownValues(t *testing.T) {
	rising := indicators.RSI([]float64{1, 2, 3, 4}, 2)
	wantRising := []float64{0, 0, 100, 100}
	assertSlice(t, "RSI rising", rising, wantRising, 1e-12)
	flat := indicators.RSI([]float64{5, 5, 5, 5}, 2)
	assertSlice(t, "RSI flat", flat, []float64{0, 0, 50, 50}, 1e-12)
	mixed := indicators.RSI([]float64{1, 2, 3, 2, 2}, 2)
	wantMixed := []float64{0, 0, 100, 50, 50}
	assertSlice(t, "RSI mixed", mixed, wantMixed, 1e-9)
	if z := indicators.RSI([]float64{1, 2}, 2); z[1] != 0 {
		t.Fatalf("insufficient data should be zero: %v", z)
	}
}

func TestATR_KnownValues(t *testing.T) {
	got := indicators.ATR(
		[]float64{10, 11, 12},
		[]float64{9, 10, 11},
		[]float64{9.5, 10.5, 11.5},
		2,
	)
	want := []float64{0, 1.25, 1.375}
	assertSlice(t, "ATR", got, want, 1e-12)
	mismatch := indicators.ATR([]float64{1, 2}, []float64{1}, []float64{1, 2}, 1)
	if mismatch[0] != 0 || mismatch[1] != 0 {
		t.Fatalf("mismatched lengths should be zeros: %v", mismatch)
	}
}

func TestBollinger_KnownValues(t *testing.T) {
	middle, upper, lower := indicators.Bollinger([]float64{1, 2, 3, 4}, 3, 2)
	std := math.Sqrt(2.0 / 3.0)
	assertSlice(t, "middle", middle, []float64{0, 0, 2, 3}, 1e-12)
	assertSlice(t, "upper", upper, []float64{0, 0, 2 + 2*std, 3 + 2*std}, 1e-12)
	assertSlice(t, "lower", lower, []float64{0, 0, 2 - 2*std, 3 - 2*std}, 1e-12)
	m, u, l := indicators.Bollinger([]float64{1, 2}, 3, 2)
	if m[1] != 0 || u[1] != 0 || l[1] != 0 {
		t.Fatalf("short series should be zeros")
	}
}

func TestMACD_KnownValues(t *testing.T) {
	line, sig, hist := indicators.MACD([]float64{1, 2, 3, 4, 5, 6}, 2, 3, 2)
	assertSlice(t, "line", line, []float64{0, 0, 0.5, 0.5, 0.5, 0.5}, 1e-12)
	assertSlice(t, "signal", sig, []float64{0, 0, 0, 0.5, 0.5, 0.5}, 1e-12)
	assertSlice(t, "hist", hist, []float64{0, 0, 0, 0, 0, 0}, 1e-12)
	line, sig, hist = indicators.MACD([]float64{1}, 2, 3, 2)
	if line[0] != 0 || sig[0] != 0 || hist[0] != 0 {
		t.Fatalf("short series should be zeros")
	}
}

func assertSlice(t *testing.T, label string, got, want []float64, tol float64) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: len=%d want %d", label, len(got), len(want))
	}
	for i := range want {
		if math.Abs(got[i]-want[i]) > tol {
			t.Fatalf("%s[%d]=%v want %v (tol %g)", label, i, got[i], want[i], tol)
		}
	}
}

type refModule struct {
	ctx   context.Context
	mod   api.Module
	mem   api.Memory
	alloc api.Function
}

func loadIndicatorRef(t *testing.T) *refModule {
	t.Helper()
	raw, err := os.ReadFile("../testdata/indicator_ref.wasm")
	if err != nil {
		t.Fatalf("read indicator_ref.wasm: %v", err)
	}
	ctx := context.Background()
	rt := wazero.NewRuntime(ctx)
	t.Cleanup(func() { _ = rt.Close(context.Background()) })
	env := rt.NewHostModuleBuilder("env")
	env.NewFunctionBuilder().WithFunc(func(_ context.Context, _ api.Module, _, _, _, _ uint32) {}).Export("abort")
	if _, err := env.Instantiate(ctx); err != nil {
		t.Fatalf("instantiate env: %v", err)
	}
	compiled, err := rt.CompileModule(ctx, raw)
	if err != nil {
		t.Fatalf("compile indicator_ref.wasm: %v", err)
	}
	mod, err := rt.InstantiateModule(ctx, compiled, wazero.NewModuleConfig().WithName("indicator_ref_test"))
	if err != nil {
		t.Fatalf("instantiate indicator_ref.wasm: %v", err)
	}
	rm := &refModule{ctx: ctx, mod: mod, mem: mod.Memory(), alloc: mod.ExportedFunction("__new")}
	if rm.mem == nil || rm.alloc == nil {
		t.Fatalf("indicator_ref module missing memory/__new")
	}
	return rm
}

func (r *refModule) writeF64s(t *testing.T, values []float64) (uint32, uint32) {
	t.Helper()
	res, err := r.alloc.Call(r.ctx, uint64(uint32(len(values)*8)), 0)
	if err != nil || len(res) == 0 {
		t.Fatalf("__new: %v", err)
	}
	ptr := uint32(res[0])
	buf := make([]byte, len(values)*8)
	for i, v := range values {
		binary.LittleEndian.PutUint64(buf[i*8:(i+1)*8], math.Float64bits(v))
	}
	if !r.mem.Write(ptr, buf) {
		t.Fatalf("memory write failed")
	}
	return ptr, uint32(len(values))
}

func TestIndicators_ParityWithASReference(t *testing.T) {
	rm := loadIndicatorRef(t)
	n := 80
	closes := make([]float64, n)
	highs := make([]float64, n)
	lows := make([]float64, n)
	for i := 0; i < n; i++ {
		c := 100 + 8*math.Sin(float64(i)/4.0) + 0.05*float64(i)
		closes[i] = c
		highs[i] = c + 1.2 + 0.1*float64(i%3)
		lows[i] = c - 0.9 - 0.1*float64(i%4)
	}
	cPtr, cLen := rm.writeF64s(t, closes)
	hPtr, _ := rm.writeF64s(t, highs)
	lPtr, _ := rm.writeF64s(t, lows)

	const period = 14
	const fast, slow, signal = 5, 12, 4
	smaGo := indicators.SMA(closes, period)
	emaGo := indicators.EMA(closes, period)
	rsiGo := indicators.RSI(closes, period)
	atrGo := indicators.ATR(highs, lows, closes, period)
	midGo, upGo, lowGo := indicators.Bollinger(closes, period, 2.0)
	macdGo, sigGo, histGo := indicators.MACD(closes, fast, slow, signal)

	check := func(label string, want, got float64, idx int) {
		t.Helper()
		if math.Abs(got-want) > 1e-12 {
			t.Fatalf("%s parity mismatch at index %d: go=%v as=%v", label, idx, want, got)
		}
	}
	for _, idx := range []int{0, period - 2, period - 1, period, 40, n - 1} {
		if idx < 0 || idx >= n {
			continue
		}
		check("sma", smaGo[idx], refSMA(t, rm, cPtr, cLen, period, idx), idx)
		check("ema", emaGo[idx], refEMA(t, rm, cPtr, cLen, period, idx), idx)
		check("rsi", rsiGo[idx], refRSI(t, rm, cPtr, cLen, period, idx), idx)
		check("atr", atrGo[idx], refATR(t, rm, hPtr, lPtr, cPtr, cLen, period, idx), idx)
		for band, want := range []float64{midGo[idx], upGo[idx], lowGo[idx]} {
			got := refBollinger(t, rm, cPtr, cLen, period, 2.0, idx, band)
			check("bollinger", want, got, idx)
		}
		check("macd", macdGo[idx], refMACD(t, rm, cPtr, cLen, fast, slow, signal, idx, 0), idx)
		check("macd_signal", sigGo[idx], refMACD(t, rm, cPtr, cLen, fast, slow, signal, idx, 1), idx)
		check("macd_hist", histGo[idx], refMACD(t, rm, cPtr, cLen, fast, slow, signal, idx, 2), idx)
	}
}

func refSMA(t *testing.T, rm *refModule, ptr, length uint32, period, idx int) float64 {
	t.Helper()
	return callIndexed(t, rm, "ref_sma", ptr, length, period, idx)
}

func refEMA(t *testing.T, rm *refModule, ptr, length uint32, period, idx int) float64 {
	t.Helper()
	return callIndexed(t, rm, "ref_ema", ptr, length, period, idx)
}

func refRSI(t *testing.T, rm *refModule, ptr, length uint32, period, idx int) float64 {
	t.Helper()
	return callIndexed(t, rm, "ref_rsi", ptr, length, period, idx)
}

func callIndexed(t *testing.T, rm *refModule, name string, ptr, length uint32, period, idx int) float64 {
	t.Helper()
	fn := rm.mod.ExportedFunction(name)
	if fn == nil {
		t.Fatalf("missing export %q", name)
	}
	res, err := fn.Call(rm.ctx, uint64(ptr), uint64(length), uint64(period), uint64(idx))
	if err != nil || len(res) != 1 {
		t.Fatalf("%s call: %v", name, err)
	}
	return math.Float64frombits(res[0])
}

func refATR(t *testing.T, rm *refModule, hPtr, lPtr, cPtr uint32, length uint32, period, idx int) float64 {
	t.Helper()
	fn := rm.mod.ExportedFunction("ref_atr")
	res, err := fn.Call(rm.ctx, uint64(hPtr), uint64(lPtr), uint64(cPtr), uint64(length), uint64(period), uint64(idx))
	if err != nil || len(res) != 1 {
		t.Fatalf("ref_atr call: %v", err)
	}
	return math.Float64frombits(res[0])
}

func refBollinger(t *testing.T, rm *refModule, ptr, length uint32, period int, mult float64, idx, band int) float64 {
	t.Helper()
	fn := rm.mod.ExportedFunction("ref_bollinger")
	res, err := fn.Call(rm.ctx, uint64(ptr), uint64(length), uint64(period), math.Float64bits(mult), uint64(idx), uint64(band))
	if err != nil || len(res) != 1 {
		t.Fatalf("ref_bollinger call: %v", err)
	}
	return math.Float64frombits(res[0])
}

func refMACD(t *testing.T, rm *refModule, ptr, length uint32, fast, slow, signal, idx, kind int) float64 {
	t.Helper()
	fn := rm.mod.ExportedFunction("ref_macd")
	res, err := fn.Call(rm.ctx, uint64(ptr), uint64(length), uint64(fast), uint64(slow), uint64(signal), uint64(idx), uint64(kind))
	if err != nil || len(res) != 1 {
		t.Fatalf("ref_macd call: %v", err)
	}
	return math.Float64frombits(res[0])
}
