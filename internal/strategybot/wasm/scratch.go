package wasm

import (
	"context"
	"fmt"

	"github.com/tetratelabs/wazero/api"
)

type scratchAlloc struct {
	ptr      uint32
	capacity int
}

// ensureScratch returns a guest-memory address with at least n bytes, growing
// the session buffer as needed. It prefers the AssemblyScript allocator export
// __new (safe, outside the guest heap bookkeeping); when the strategy was
// compiled without --exportRuntime it falls back to pages grown at the end of
// linear memory.
func (s *Session) ensureScratch(ctx context.Context, sc *scratchAlloc, n int) (uint32, error) {
	if n < 0 {
		return 0, ErrInvalidMemoryRange
	}
	if n == 0 {
		return 0, nil
	}
	if sc.capacity >= n && sc.ptr != 0 {
		return sc.ptr, nil
	}
	if s.fnAlloc != nil {
		res, err := s.fnAlloc.Call(ctx, uint64(uint32(n)), uint64(guestAllocID))
		if err != nil {
			return 0, fmt.Errorf("%w: %v", ErrGuestAllocFailed, err)
		}
		if len(res) == 0 {
			return 0, fmt.Errorf("%w: __new returned no value", ErrGuestAllocFailed)
		}
		ptr := uint32(res[0])
		if ptr == 0 || !s.rangeInMemory(ptr, uint32(n)) {
			return 0, fmt.Errorf("%w: __new returned invalid pointer %d for %d bytes", ErrGuestAllocFailed, ptr, n)
		}
		sc.ptr = ptr
		sc.capacity = n
		return ptr, nil
	}
	pages := uint32((n + 65535) / 65536)
	prev, ok := s.mem.Grow(pages)
	if !ok {
		return 0, ErrMemoryLimit
	}
	ptr := prev * 65536
	if !s.rangeInMemory(ptr, uint32(n)) {
		return 0, ErrMemoryLimit
	}
	sc.ptr = ptr
	sc.capacity = int(pages) * 65536
	return ptr, nil
}

func (s *Session) rangeInMemory(ptr, n uint32) bool {
	if s.mem == nil {
		return false
	}
	size := uint64(s.mem.Size())
	return uint64(ptr) <= size && uint64(ptr)+uint64(n) <= size
}

func (s *Session) readGuestBytes(mod api.Module, ptr, length uint32) ([]byte, error) {
	mem := mod.Memory()
	if mem == nil {
		return nil, ErrInvalidMemoryRange
	}
	size := uint64(mem.Size())
	if uint64(ptr) > size || uint64(ptr)+uint64(length) > size {
		return nil, ErrInvalidMemoryRange
	}
	b, ok := mem.Read(ptr, length)
	if !ok {
		return nil, ErrInvalidMemoryRange
	}
	out := make([]byte, len(b))
	copy(out, b)
	return out, nil
}
