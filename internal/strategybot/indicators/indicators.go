// Package indicators implements the P2 built-in indicators exposed to
// strategies through the wasm host ABI (contract v1.2 §5). Every function
// returns a slice with the same length as the input series; warmup positions
// and invalid parameters are 0 (documented in internal/strategybot/abi/ABI.md).
package indicators

import "math"

// SMA returns the simple moving average of values over period.
func SMA(values []float64, period int) []float64 {
	n := len(values)
	out := make([]float64, n)
	if period <= 0 || n < period {
		return out
	}
	for i := period - 1; i < n; i++ {
		sum := 0.0
		for j := i - period + 1; j <= i; j++ {
			sum += values[j]
		}
		out[i] = sum / float64(period)
	}
	return out
}

// EMA returns the exponential moving average of values over period, seeded
// with the SMA of the first period values and k = 2/(period+1).
func EMA(values []float64, period int) []float64 {
	n := len(values)
	out := make([]float64, n)
	if period <= 0 || n < period {
		return out
	}
	sum := 0.0
	for i := 0; i < period; i++ {
		sum += values[i]
	}
	prev := sum / float64(period)
	out[period-1] = prev
	k := 2.0 / float64(period+1)
	oneMinusK := 1.0 - k
	for i := period; i < n; i++ {
		prev = values[i]*k + prev*oneMinusK
		out[i] = prev
	}
	return out
}

// RSI returns Wilder's RSI of closes over period.
func RSI(values []float64, period int) []float64 {
	n := len(values)
	out := make([]float64, n)
	if period <= 0 || n <= period {
		return out
	}
	avgGain := 0.0
	avgLoss := 0.0
	for i := 1; i <= period; i++ {
		change := values[i] - values[i-1]
		if change > 0 {
			avgGain += change
		} else if change < 0 {
			avgLoss += -change
		}
	}
	avgGain /= float64(period)
	avgLoss /= float64(period)
	out[period] = rsiValue(avgGain, avgLoss)
	p := float64(period)
	for i := period + 1; i < n; i++ {
		change := values[i] - values[i-1]
		gain := 0.0
		loss := 0.0
		if change > 0 {
			gain = change
		} else if change < 0 {
			loss = -change
		}
		avgGain = (avgGain*(p-1) + gain) / p
		avgLoss = (avgLoss*(p-1) + loss) / p
		out[i] = rsiValue(avgGain, avgLoss)
	}
	return out
}

func rsiValue(avgGain, avgLoss float64) float64 {
	if avgLoss == 0 {
		if avgGain == 0 {
			return 50
		}
		return 100
	}
	rs := avgGain / avgLoss
	return 100 - 100/(1+rs)
}

// ATR returns Wilder's Average True Range. highs, lows and closes must have
// the same length; otherwise zeros are returned.
func ATR(highs, lows, closes []float64, period int) []float64 {
	n := len(closes)
	out := make([]float64, n)
	if period <= 0 || n < period || len(highs) != n || len(lows) != n {
		return out
	}
	tr := make([]float64, n)
	tr[0] = highs[0] - lows[0]
	for i := 1; i < n; i++ {
		hl := highs[i] - lows[i]
		hc := math.Abs(highs[i] - closes[i-1])
		lc := math.Abs(lows[i] - closes[i-1])
		v := hl
		if hc > v {
			v = hc
		}
		if lc > v {
			v = lc
		}
		tr[i] = v
	}
	sum := 0.0
	for i := 0; i < period; i++ {
		sum += tr[i]
	}
	prev := sum / float64(period)
	out[period-1] = prev
	p := float64(period)
	for i := period; i < n; i++ {
		prev = (prev*(p-1) + tr[i]) / p
		out[i] = prev
	}
	return out
}

// Bollinger returns the middle (SMA), upper and lower Bollinger bands with a
// population standard deviation over period.
func Bollinger(values []float64, period int, mult float64) (middle, upper, lower []float64) {
	n := len(values)
	middle = make([]float64, n)
	upper = make([]float64, n)
	lower = make([]float64, n)
	if period <= 0 || n < period || math.IsNaN(mult) || math.IsInf(mult, 0) {
		return middle, upper, lower
	}
	for i := period - 1; i < n; i++ {
		sum := 0.0
		for j := i - period + 1; j <= i; j++ {
			sum += values[j]
		}
		mean := sum / float64(period)
		variance := 0.0
		for j := i - period + 1; j <= i; j++ {
			d := values[j] - mean
			variance += d * d
		}
		variance /= float64(period)
		std := math.Sqrt(variance)
		middle[i] = mean
		upper[i] = mean + mult*std
		lower[i] = mean - mult*std
	}
	return middle, upper, lower
}

// MACD returns the MACD line, signal line and histogram. The MACD line is
// valid from index max(fast, slow)-1; the signal EMA starts at that index.
func MACD(values []float64, fast, slow, signal int) (line, signalLine, hist []float64) {
	n := len(values)
	line = make([]float64, n)
	signalLine = make([]float64, n)
	hist = make([]float64, n)
	if fast <= 0 || slow <= 0 || signal <= 0 || n == 0 {
		return line, signalLine, hist
	}
	fastEMA := EMA(values, fast)
	slowEMA := EMA(values, slow)
	start := slow - 1
	if fast-1 > start {
		start = fast - 1
	}
	if start >= n {
		return line, signalLine, hist
	}
	for i := start; i < n; i++ {
		line[i] = fastEMA[i] - slowEMA[i]
	}
	sigSlice := make([]float64, n-start)
	for i := start; i < n; i++ {
		sigSlice[i-start] = line[i]
	}
	sig := EMA(sigSlice, signal)
	for i := range sigSlice {
		signalLine[start+i] = sig[i]
		if i >= signal-1 {
			hist[start+i] = line[start+i] - sig[i]
		}
	}
	return line, signalLine, hist
}
