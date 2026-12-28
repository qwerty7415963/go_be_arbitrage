package wasm

import (
	"context"
	"fmt"
	"time"

	"github.com/tetratelabs/wazero"

	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/abi"
)

// ProbeSchemaVersion instantiates wasmBytes in a throwaway sandbox and calls
// the get_schema_version export without running on_init. It is used by the
// compiler to stamp Artifact.SchemaVersion.
func ProbeSchemaVersion(ctx context.Context, wasmBytes []byte) (int, error) {
	if len(wasmBytes) == 0 {
		return 0, ErrInvalidWasm
	}
	rtCfg := wazero.NewRuntimeConfig().WithMemoryLimitPages(abi.MaxMemoryPages)
	rt := wazero.NewRuntimeWithConfig(ctx, rtCfg)
	defer func() { _ = rt.Close(context.Background()) }()

	probe := &Session{
		opts: Options{
			Clock:       func() int64 { return 0 },
			CallTimeout: 5 * time.Second,
		},
		rt: rt,
	}
	if err := probe.registerHost(ctx, rt); err != nil {
		return 0, err
	}
	mod, err := rt.InstantiateWithConfig(ctx, wasmBytes, wazero.NewModuleConfig().WithName("strategy"))
	if err != nil {
		return 0, fmt.Errorf("wasm: instantiate: %w", err)
	}
	probe.mod = mod
	probe.mem = mod.Memory()
	if probe.mem == nil {
		return 0, ErrMissingMemory
	}
	fn := mod.ExportedFunction(abi.ExportGetSchemaVersion)
	if fn == nil {
		return 0, fmt.Errorf("%w: %s", ErrMissingExport, abi.ExportGetSchemaVersion)
	}
	probe.fnGetSchemaVersion = fn
	probe.opts.CallTimeout = 5 * time.Second
	v, err := probe.fetchSchemaVersion(ctx)
	if err != nil {
		return 0, err
	}
	if v <= 0 {
		return 0, fmt.Errorf("%w: invalid schema version %d", ErrUnsupportedSchemaVersion, v)
	}
	return v, nil
}
