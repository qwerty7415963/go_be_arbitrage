// Package compile turns AssemblyScript strategy source into verified wasm
// artifacts (contract v1.1 §4.7).
package compile

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// PinnedCompilerVersion is the AssemblyScript version pinned by
// tools/strategy-compiler/package.json.
const PinnedCompilerVersion = "0.28.21"

var wasmMagic = []byte{0x00, 0x61, 0x73, 0x6D}

// Errors returned by the compile package.
var (
	// ErrBackendUnavailable signals node or the pinned assemblyscript package
	// is missing; callers surface compile_backend_unavailable.
	ErrBackendUnavailable = errors.New("compile_backend_unavailable")
	// ErrHashMismatch signals an artifact whose bytes do not match the
	// expected SHA-256.
	ErrHashMismatch = errors.New("compile: artifact sha256 mismatch")
	// ErrInvalidArtifact signals malformed artifact bytes or hash metadata.
	ErrInvalidArtifact = errors.New("compile: invalid artifact")
)

// Artifact is the result of compiling strategy source (contract §4.7).
type Artifact struct {
	Wasm            []byte `json:"-"`
	SHA256          string `json:"sha256"`
	CompilerVersion string `json:"compiler_version"`
	SchemaVersion   int    `json:"schema_version"`
}

// Verify checks that the wasm bytes still match the artifact SHA-256.
func (a Artifact) Verify() error {
	_, err := Load(a.Wasm, a.SHA256)
	return err
}

// Compiler builds a strategy source string into a verified wasm artifact.
type Compiler interface {
	Build(ctx context.Context, source string) (Artifact, error)
}

// CompileError carries CLI diagnostics (including AssemblyScript source line
// info) from a failed compile.
type CompileError struct {
	ExitCode int
	Output   string
	Err      error
}

// Error implements error.
func (e *CompileError) Error() string {
	out := strings.TrimSpace(e.Output)
	if out != "" {
		return fmt.Sprintf("compile failed: %s", out)
	}
	if e.Err != nil {
		return fmt.Sprintf("compile failed: %v", e.Err)
	}
	return fmt.Sprintf("compile failed with exit code %d", e.ExitCode)
}

// Unwrap exposes the underlying error.
func (e *CompileError) Unwrap() error { return e.Err }

// SHA256Hex returns the lowercase hex SHA-256 digest of data.
func SHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Load verifies a stored artifact before use (SBOT-U-18): non-empty wasm magic,
// well-formed expected hash and a constant-time SHA-256 comparison. Returns
// the wasm bytes when they match.
func Load(wasmBytes []byte, expectedSHA256 string) ([]byte, error) {
	if len(wasmBytes) == 0 || !bytes.HasPrefix(wasmBytes, wasmMagic) {
		return nil, fmt.Errorf("%w: not a wasm binary", ErrInvalidArtifact)
	}
	exp := strings.ToLower(strings.TrimSpace(expectedSHA256))
	if len(exp) != sha256.Size*2 {
		return nil, fmt.Errorf("%w: malformed sha256 %q", ErrInvalidArtifact, expectedSHA256)
	}
	if _, err := hex.DecodeString(exp); err != nil {
		return nil, fmt.Errorf("%w: malformed sha256 %q", ErrInvalidArtifact, expectedSHA256)
	}
	actual := SHA256Hex(wasmBytes)
	if subtle.ConstantTimeCompare([]byte(actual), []byte(exp)) != 1 {
		return nil, fmt.Errorf("%w: expected %s, got %s", ErrHashMismatch, exp, actual)
	}
	return wasmBytes, nil
}
