package abi

import (
	"fmt"
	"unicode/utf8"
)

// ReadString reads a UTF-8 string from guest memory bytes starting at ptr.
// length is the byte length (contract §2.1 string convention). Bounds and
// UTF-8 validity are enforced.
func ReadString(mem []byte, ptr, length uint32) (string, error) {
	if uint64(ptr) > uint64(len(mem)) || uint64(ptr)+uint64(length) > uint64(len(mem)) {
		return "", fmt.Errorf("%w: ptr=%d len=%d mem=%d", ErrOutOfBounds, ptr, length, len(mem))
	}
	b := mem[ptr : ptr+length]
	if !utf8.Valid(b) {
		return "", ErrInvalidUTF8
	}
	return string(b), nil
}

// WriteString writes the UTF-8 bytes of s into dst (typically the guest memory
// slice starting at ptr). Returns the number of bytes written.
func WriteString(dst []byte, s string) (int, error) {
	if len(dst) < len(s) {
		return 0, fmt.Errorf("%w: need %d bytes, got %d", ErrShortBuffer, len(s), len(dst))
	}
	return copy(dst, s), nil
}

// EncodeString returns the UTF-8 bytes of s (roundtrip helper for tests and
// host-side buffer preparation).
func EncodeString(s string) []byte {
	if s == "" {
		return []byte{}
	}
	return []byte(s)
}

// StringByteLength returns the UTF-8 byte length of s.
func StringByteLength(s string) int {
	return len(s)
}
