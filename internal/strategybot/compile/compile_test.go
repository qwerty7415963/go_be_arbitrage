package compile_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/compile"
)

func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "testdata", name))
	if err != nil {
		t.Fatalf("read testdata %s: %v", name, err)
	}
	return b
}

func skipIfBackendUnavailable(t *testing.T, err error) {
	t.Helper()
	if errors.Is(err, compile.ErrBackendUnavailable) {
		t.Skipf("compile backend unavailable: %v", err)
	}
}

func TestNodeCompiler_BuildValidSource(t *testing.T) {
	source := string(readTestdata(t, "sma_cross.asc"))
	c := compile.NewNodeCompiler()
	art, err := c.Build(context.Background(), source)
	skipIfBackendUnavailable(t, err)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(art.Wasm) == 0 || string(art.Wasm[:4]) != "\x00asm" {
		t.Fatalf("artifact is not wasm (len=%d)", len(art.Wasm))
	}
	if art.SHA256 != compile.SHA256Hex(art.Wasm) || len(art.SHA256) != 64 {
		t.Fatalf("sha256 mismatch: %q", art.SHA256)
	}
	if art.CompilerVersion != compile.PinnedCompilerVersion {
		t.Fatalf("compiler_version=%q want %q", art.CompilerVersion, compile.PinnedCompilerVersion)
	}
	if art.SchemaVersion != 1 {
		t.Fatalf("schema_version=%d want 1", art.SchemaVersion)
	}
	if err := art.Verify(); err != nil {
		t.Fatalf("artifact verify: %v", err)
	}
	if _, err := compile.Load(art.Wasm, art.SHA256); err != nil {
		t.Fatalf("Load: %v", err)
	}
}

func TestNodeCompiler_BuildInvalidSourceHasLineInfo(t *testing.T) {
	source := strings.Join([]string{
		"export function on_init(): i32 {",
		"  let a: i32 = 1;",
		"  return missingSymbol;",
		"}",
		"",
	}, "\n")
	c := compile.NewNodeCompiler()
	_, err := c.Build(context.Background(), source)
	skipIfBackendUnavailable(t, err)
	if err == nil {
		t.Fatalf("expected compile error")
	}
	var cerr *compile.CompileError
	if !errors.As(err, &cerr) {
		t.Fatalf("expected *CompileError, got %T: %v", err, err)
	}
	if cerr.ExitCode == 0 {
		t.Fatalf("exit code should be non-zero: %+v", cerr)
	}
	if !strings.Contains(cerr.Output, "TS2304") {
		t.Fatalf("output missing diagnostic code TS2304:\n%s", cerr.Output)
	}
	if !strings.Contains(cerr.Output, "strategy.ts(3,") {
		t.Fatalf("output missing source line info strategy.ts(3,...):\n%s", cerr.Output)
	}
	if !strings.Contains(err.Error(), "strategy.ts(3,") {
		t.Fatalf("error string missing source line info: %v", err)
	}
}

func TestNodeCompiler_BuildDeterministic(t *testing.T) {
	source := string(readTestdata(t, "sma_cross.asc"))
	c := compile.NewNodeCompiler()
	first, err := c.Build(context.Background(), source)
	skipIfBackendUnavailable(t, err)
	if err != nil {
		t.Fatalf("first build: %v", err)
	}
	second, err := c.Build(context.Background(), source)
	if err != nil {
		t.Fatalf("second build: %v", err)
	}
	if first.SHA256 != second.SHA256 || first.SHA256 == "" {
		t.Fatalf("non-deterministic build: %s vs %s", first.SHA256, second.SHA256)
	}
	if len(first.Wasm) != len(second.Wasm) {
		t.Fatalf("wasm length differs: %d vs %d", len(first.Wasm), len(second.Wasm))
	}
	fixture := readTestdata(t, "sma_cross.wasm")
	if first.SHA256 != compile.SHA256Hex(fixture) {
		t.Fatalf("build %s differs from committed fixture %s", first.SHA256, compile.SHA256Hex(fixture))
	}
}

func TestLoad_ArtifactHashMismatch(t *testing.T) {
	wasm := readTestdata(t, "sma_cross.wasm")
	good := compile.SHA256Hex(wasm)
	if _, err := compile.Load(wasm, good); err != nil {
		t.Fatalf("Load good artifact: %v", err)
	}
	if _, err := compile.Load(wasm, strings.ToUpper(good)); err != nil {
		t.Fatalf("Load good artifact with uppercase hash: %v", err)
	}
	wrong := strings.Repeat("0", 64)
	if _, err := compile.Load(wasm, wrong); !errors.Is(err, compile.ErrHashMismatch) {
		t.Fatalf("expected ErrHashMismatch, got %v", err)
	}
	tampered := append([]byte(nil), wasm...)
	tampered[len(tampered)-1] ^= 0xff
	if _, err := compile.Load(tampered, good); !errors.Is(err, compile.ErrHashMismatch) {
		t.Fatalf("tampered wasm should mismatch, got %v", err)
	}
	if _, err := compile.Load([]byte("not wasm"), compile.SHA256Hex([]byte("not wasm"))); !errors.Is(err, compile.ErrInvalidArtifact) {
		t.Fatalf("non-wasm should be invalid artifact: %v", err)
	}
	if _, err := compile.Load(wasm, "abc"); !errors.Is(err, compile.ErrInvalidArtifact) {
		t.Fatalf("malformed hash should be invalid artifact: %v", err)
	}
	if _, err := compile.Load(nil, good); !errors.Is(err, compile.ErrInvalidArtifact) {
		t.Fatalf("empty wasm should be invalid artifact: %v", err)
	}
}

func TestArtifact_Verify(t *testing.T) {
	wasm := readTestdata(t, "sma_cross.wasm")
	art := compile.Artifact{Wasm: wasm, SHA256: compile.SHA256Hex(wasm)}
	if err := art.Verify(); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	art.SHA256 = strings.Repeat("f", 64)
	if err := art.Verify(); !errors.Is(err, compile.ErrHashMismatch) {
		t.Fatalf("Verify mismatch: %v", err)
	}
}

func TestSHA256Hex_KnownVector(t *testing.T) {
	if got := compile.SHA256Hex([]byte("abc")); got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatalf("sha256(abc)=%s", got)
	}
}

func TestNodeCompiler_BackendUnavailableNodeMissing(t *testing.T) {
	c := &compile.NodeCompiler{NodeBin: "definitely-not-a-node-binary-sbot", Timeout: time.Second}
	_, err := c.Build(context.Background(), "export function on_init(): i32 { return 0; }")
	if !errors.Is(err, compile.ErrBackendUnavailable) {
		t.Fatalf("expected ErrBackendUnavailable, got %v", err)
	}
	if !strings.Contains(err.Error(), "compile_backend_unavailable") {
		t.Fatalf("error should contain compile_backend_unavailable: %v", err)
	}
}

func TestNodeCompiler_BackendUnavailableScriptMissing(t *testing.T) {
	c := &compile.NodeCompiler{NodeBin: "node", ScriptPath: filepath.Join(t.TempDir(), "missing", "compile.mjs"), Timeout: time.Second}
	_, err := c.Build(context.Background(), "export function on_init(): i32 { return 0; }")
	if !errors.Is(err, compile.ErrBackendUnavailable) {
		t.Fatalf("expected ErrBackendUnavailable, got %v", err)
	}
}

func TestNodeCompiler_TimeoutKillsProcess(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node executable not available in PATH")
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "node_modules", "assemblyscript"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "node_modules", "assemblyscript", "package.json"), []byte(`{"version":"0.28.21"}`), 0o600); err != nil {
		t.Fatalf("write package.json: %v", err)
	}
	script := filepath.Join(dir, "compile.mjs")
	if err := os.WriteFile(script, []byte("setInterval(() => {}, 1000);\n"), 0o600); err != nil {
		t.Fatalf("write script: %v", err)
	}
	c := &compile.NodeCompiler{NodeBin: "node", ScriptPath: script, Timeout: 150 * time.Millisecond}
	start := time.Now()
	_, err := c.Build(context.Background(), "export function on_init(): i32 { return 0; }")
	if err == nil {
		t.Fatalf("expected timeout error")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded, got %v", err)
	}
	if !strings.Contains(err.Error(), "compile_timeout") {
		t.Fatalf("error should mention compile_timeout: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("timeout took too long: %s", elapsed)
	}
}

func TestDefaultCompilerScript_Found(t *testing.T) {
	p, err := compile.DefaultCompilerScript()
	if err != nil {
		t.Skipf("compiler script not found: %v", err)
	}
	if !filepath.IsAbs(p) {
		t.Fatalf("expected absolute path, got %s", p)
	}
	if st, err := os.Stat(p); err != nil || st.IsDir() {
		t.Fatalf("script path invalid: %s err=%v", p, err)
	}
}
