package abi

import (
	"encoding/binary"
	"fmt"
	"math"
)

// Candle is the 48-byte packed OHLCV bar exchanged with strategy wasm.
//
// Layout (little-endian, packed, no implicit padding between fields):
//
//	offset 0  open   f64
//	offset 8  high   f64
//	offset 16 low    f64
//	offset 24 close  f64
//	offset 32 volume f64
//	offset 40 ts     i64 (Unix milliseconds)
type Candle struct {
	Open   float64
	High   float64
	Low    float64
	Close  float64
	Volume float64
	TS     int64
}

// EncodeCandle writes c into dst using the packed 48-byte layout.
func EncodeCandle(dst []byte, c Candle) error {
	if len(dst) < CandleSize {
		return fmt.Errorf("%w: need %d bytes, got %d", ErrShortBuffer, CandleSize, len(dst))
	}
	binary.LittleEndian.PutUint64(dst[0:8], math.Float64bits(c.Open))
	binary.LittleEndian.PutUint64(dst[8:16], math.Float64bits(c.High))
	binary.LittleEndian.PutUint64(dst[16:24], math.Float64bits(c.Low))
	binary.LittleEndian.PutUint64(dst[24:32], math.Float64bits(c.Close))
	binary.LittleEndian.PutUint64(dst[32:40], math.Float64bits(c.Volume))
	binary.LittleEndian.PutUint64(dst[40:48], uint64(c.TS))
	return nil
}

// DecodeCandle reads a packed 48-byte Candle from src.
func DecodeCandle(src []byte) (Candle, error) {
	if len(src) < CandleSize {
		return Candle{}, fmt.Errorf("%w: need %d bytes, got %d", ErrShortBuffer, CandleSize, len(src))
	}
	return Candle{
		Open:   math.Float64frombits(binary.LittleEndian.Uint64(src[0:8])),
		High:   math.Float64frombits(binary.LittleEndian.Uint64(src[8:16])),
		Low:    math.Float64frombits(binary.LittleEndian.Uint64(src[16:24])),
		Close:  math.Float64frombits(binary.LittleEndian.Uint64(src[24:32])),
		Volume: math.Float64frombits(binary.LittleEndian.Uint64(src[32:40])),
		TS:     int64(binary.LittleEndian.Uint64(src[40:48])),
	}, nil
}

// EncodeCandles packs candles into a new little-endian buffer.
func EncodeCandles(candles []Candle) []byte {
	out := make([]byte, len(candles)*CandleSize)
	for i, c := range candles {
		_ = EncodeCandle(out[i*CandleSize:(i+1)*CandleSize], c)
	}
	return out
}

// DecodeCandles unpacks a buffer of packed 48-byte candles.
func DecodeCandles(src []byte) ([]Candle, error) {
	if len(src)%CandleSize != 0 {
		return nil, fmt.Errorf("%w: length %d is not a multiple of %d", ErrInvalidRange, len(src), CandleSize)
	}
	n := len(src) / CandleSize
	out := make([]Candle, n)
	for i := 0; i < n; i++ {
		c, err := DecodeCandle(src[i*CandleSize : (i+1)*CandleSize])
		if err != nil {
			return nil, err
		}
		out[i] = c
	}
	return out, nil
}

// GetCandles resolves a (from, count) window against series and packs the
// selected candles into out. count is clamped to the available bars
// (from+count may exceed len(series)); negative from/count is rejected.
// Returns the number of candles written. It mirrors the host get_candles
// semantics for callers that do not have raw guest memory at hand.
func GetCandles(series []Candle, from, count int, out []byte) (int, error) {
	if from < 0 || count < 0 {
		return 0, fmt.Errorf("%w: from=%d count=%d", ErrInvalidRange, from, count)
	}
	if from >= len(series) || count == 0 {
		return 0, nil
	}
	n := count
	if available := len(series) - from; n > available {
		n = available
	}
	if len(out) < n*CandleSize {
		return 0, fmt.Errorf("%w: need %d bytes, got %d", ErrShortBuffer, n*CandleSize, len(out))
	}
	for i := 0; i < n; i++ {
		if err := EncodeCandle(out[i*CandleSize:(i+1)*CandleSize], series[from+i]); err != nil {
			return 0, err
		}
	}
	return n, nil
}
