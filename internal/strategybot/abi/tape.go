package abi

import (
	"encoding/binary"
	"fmt"
	"math"
)

// Tape is the 40-byte packed trade-tape record defined by contract §2.4.
//
// Layout (little-endian, packed):
//
//	offset 0  price     f64
//	offset 8  qty       f64
//	offset 16 ts        i64 (Unix milliseconds)
//	offset 24 side      i32
//	offset 28 aggressor i32
//	offset 32 padding   [8]byte (reserved, zeroed)
//
// side/aggressor enum values are P2 semantics; P1 freezes only the layout.
type Tape struct {
	Price     float64
	Qty       float64
	TS        int64
	Side      int32
	Aggressor int32
	Padding   [8]byte
}

// EncodeTape writes t into dst using the packed 40-byte layout.
func EncodeTape(dst []byte, t Tape) error {
	if len(dst) < TapeSize {
		return fmt.Errorf("%w: need %d bytes, got %d", ErrShortBuffer, TapeSize, len(dst))
	}
	binary.LittleEndian.PutUint64(dst[0:8], math.Float64bits(t.Price))
	binary.LittleEndian.PutUint64(dst[8:16], math.Float64bits(t.Qty))
	binary.LittleEndian.PutUint64(dst[16:24], uint64(t.TS))
	binary.LittleEndian.PutUint32(dst[24:28], uint32(t.Side))
	binary.LittleEndian.PutUint32(dst[28:32], uint32(t.Aggressor))
	copy(dst[32:40], t.Padding[:])
	return nil
}

// DecodeTape reads a packed 40-byte Tape from src.
func DecodeTape(src []byte) (Tape, error) {
	if len(src) < TapeSize {
		return Tape{}, fmt.Errorf("%w: need %d bytes, got %d", ErrShortBuffer, TapeSize, len(src))
	}
	var t Tape
	t.Price = math.Float64frombits(binary.LittleEndian.Uint64(src[0:8]))
	t.Qty = math.Float64frombits(binary.LittleEndian.Uint64(src[8:16]))
	t.TS = int64(binary.LittleEndian.Uint64(src[16:24]))
	t.Side = int32(binary.LittleEndian.Uint32(src[24:28]))
	t.Aggressor = int32(binary.LittleEndian.Uint32(src[28:32]))
	copy(t.Padding[:], src[32:40])
	return t, nil
}
