package compile

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	strategywasm "github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/wasm"
)

// DefaultCompileTimeout is the Node subprocess kill deadline (contract §4.7).
const DefaultCompileTimeout = 30 * time.Second

// NodeCompiler invokes node tools/strategy-compiler/compile.mjs in a temp dir
// with a hard timeout, then hashes the wasm and probes get_schema_version.
type NodeCompiler struct {
	NodeBin    string
	ScriptPath string
	Timeout    time.Duration
}

// NodeCompiler implements Compiler.
var _ Compiler = (*NodeCompiler)(nil)

// NewNodeCompiler returns a NodeCompiler using "node" from PATH, the repo's
// tools/strategy-compiler/compile.mjs and a 30s timeout.
func NewNodeCompiler() *NodeCompiler {
	return &NodeCompiler{NodeBin: "node", Timeout: DefaultCompileTimeout}
}

// DefaultCompilerScript locates tools/strategy-compiler/compile.mjs. It can be
// overridden with STRATEGY_COMPILER_SCRIPT.
func DefaultCompilerScript() (string, error) {
	if env := strings.TrimSpace(os.Getenv("STRATEGY_COMPILER_SCRIPT")); env != "" {
		abs, err := filepath.Abs(env)
		if err != nil {
			return "", fmt.Errorf("%w: invalid STRATEGY_COMPILER_SCRIPT: %v", ErrBackendUnavailable, err)
		}
		if !fileExists(abs) {
			return "", fmt.Errorf("%w: STRATEGY_COMPILER_SCRIPT not found: %s", ErrBackendUnavailable, abs)
		}
		return abs, nil
	}
	if _, file, _, ok := runtime.Caller(0); ok {
		candidate := filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", "tools", "strategy-compiler", "compile.mjs"))
		if fileExists(candidate) {
			return candidate, nil
		}
	}
	dir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("%w: resolve cwd: %v", ErrBackendUnavailable, err)
	}
	for i := 0; i < 6; i++ {
		candidate := filepath.Join(dir, "tools", "strategy-compiler", "compile.mjs")
		if fileExists(candidate) {
			return candidate, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", fmt.Errorf("%w: tools/strategy-compiler/compile.mjs not found", ErrBackendUnavailable)
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func (c *NodeCompiler) preflight() (nodeBin, scriptPath, compilerVersion string, err error) {
	nodeBin = c.NodeBin
	if nodeBin == "" {
		nodeBin = "node"
	}
	resolved, lookErr := exec.LookPath(nodeBin)
	if lookErr != nil {
		return "", "", "", fmt.Errorf("%w: node executable %q not found in PATH", ErrBackendUnavailable, nodeBin)
	}
	scriptPath = c.ScriptPath
	if scriptPath == "" {
		scriptPath, err = DefaultCompilerScript()
		if err != nil {
			return "", "", "", err
		}
	}
	absScript, err := filepath.Abs(scriptPath)
	if err != nil {
		return "", "", "", fmt.Errorf("%w: resolve compiler script: %v", ErrBackendUnavailable, err)
	}
	if !fileExists(absScript) {
		return "", "", "", fmt.Errorf("%w: compiler script not found: %s", ErrBackendUnavailable, absScript)
	}
	pkgPath := filepath.Join(filepath.Dir(absScript), "node_modules", "assemblyscript", "package.json")
	if !fileExists(pkgPath) {
		return "", "", "", fmt.Errorf("%w: assemblyscript %s is not installed in %s (run npm ci)", ErrBackendUnavailable, PinnedCompilerVersion, filepath.Dir(absScript))
	}
	raw, readErr := os.ReadFile(pkgPath)
	if readErr != nil {
		return "", "", "", fmt.Errorf("%w: read assemblyscript package.json: %v", ErrBackendUnavailable, readErr)
	}
	var pkg struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(raw, &pkg); err != nil || pkg.Version == "" {
		return "", "", "", fmt.Errorf("compile: cannot parse assemblyscript package.json: %v", err)
	}
	if pkg.Version != PinnedCompilerVersion {
		return "", "", "", fmt.Errorf("compile: assemblyscript version %q does not match pinned %q", pkg.Version, PinnedCompilerVersion)
	}
	return resolved, absScript, pkg.Version, nil
}

// Build compiles source to a deterministic wasm artifact. Temp sources are
// always written as strategy.ts so the wasm bytes do not depend on host paths.
func (c *NodeCompiler) Build(ctx context.Context, source string) (Artifact, error) {
	nodeBin, scriptPath, compilerVersion, err := c.preflight()
	if err != nil {
		return Artifact{}, err
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = DefaultCompileTimeout
	}
	tmpDir, err := os.MkdirTemp("", "strategy-compile-*")
	if err != nil {
		return Artifact{}, fmt.Errorf("compile: create temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	srcPath := filepath.Join(tmpDir, "strategy.ts")
	outPath := filepath.Join(tmpDir, "strategy.wasm")
	if err := os.WriteFile(srcPath, []byte(source), 0o600); err != nil {
		return Artifact{}, fmt.Errorf("compile: write source: %w", err)
	}

	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(callCtx, nodeBin, scriptPath, srcPath, outPath)
	cmd.Dir = tmpDir
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	runErr := cmd.Run()
	if runErr != nil {
		if ctx.Err() != nil {
			return Artifact{}, ctx.Err()
		}
		if errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			return Artifact{}, &CompileError{
				ExitCode: -1,
				Output:   output.String(),
				Err:      fmt.Errorf("compile_timeout: exceeded %s: %w", timeout, context.DeadlineExceeded),
			}
		}
		if errors.Is(runErr, exec.ErrNotFound) {
			return Artifact{}, fmt.Errorf("%w: %v", ErrBackendUnavailable, runErr)
		}
		if strings.Contains(output.String(), "Cannot find module") {
			return Artifact{}, fmt.Errorf("%w: %s", ErrBackendUnavailable, strings.TrimSpace(output.String()))
		}
		exitCode := -1
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		}
		return Artifact{}, &CompileError{ExitCode: exitCode, Output: output.String(), Err: runErr}
	}

	wasmBytes, err := os.ReadFile(outPath)
	if err != nil {
		return Artifact{}, &CompileError{ExitCode: 0, Output: output.String(), Err: fmt.Errorf("read wasm output: %w", err)}
	}
	if len(wasmBytes) == 0 {
		return Artifact{}, &CompileError{ExitCode: 0, Output: output.String(), Err: errors.New("compiler produced empty wasm")}
	}
	probeCtx, probeCancel := context.WithTimeout(ctx, 5*time.Second)
	defer probeCancel()
	schemaVersion, err := strategywasm.ProbeSchemaVersion(probeCtx, wasmBytes)
	if err != nil {
		return Artifact{}, fmt.Errorf("compile: probe artifact: %w", err)
	}
	return Artifact{
		Wasm:            wasmBytes,
		SHA256:          SHA256Hex(wasmBytes),
		CompilerVersion: compilerVersion,
		SchemaVersion:   schemaVersion,
	}, nil
}
