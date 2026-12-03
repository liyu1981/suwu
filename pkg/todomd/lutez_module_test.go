package todomd

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/tetratelabs/wazero"
)

// The vendored artefact must match the lock file: a stale lutez.wasm is a
// silent mis-parse waiting to happen, so it is checked before any parse test.
func TestVendoredPinMatchesLock(t *testing.T) {
	if err := VerifyPin(); err != nil {
		t.Fatal(err)
	}
	lock, err := Lock()
	if err != nil {
		t.Fatal(err)
	}
	// The on-disk copy and the embedded copy are the same bytes.
	raw, err := os.ReadFile(filepath.Join("lutez", "lock.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != string(lutezLockJSON) {
		t.Fatal("embedded lock.json differs from lutez/lock.json on disk")
	}
	if lock.Release != "v0.3.1" {
		t.Errorf("release = %q, want v0.3.1", lock.Release)
	}
	if got := sha256Hex(lutezWASM); got != lock.Wasm.SHA256 {
		t.Errorf("wasm sha256 = %s, want %s", got, lock.Wasm.SHA256)
	}
}

// The module must stay import-free: wazero would otherwise need a host module,
// and a module that wants imports is not the freestanding build we pinned.
func TestEmbeddedModuleHasNoImports(t *testing.T) {
	ctx := context.Background()
	rt := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfig())
	defer func() { _ = rt.Close(ctx) }()

	compiled, err := rt.CompileModule(ctx, Wasm())
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	defer func() { _ = compiled.Close(ctx) }()

	if got := len(compiled.ImportedFunctions()); got != 0 {
		t.Errorf("imported functions = %d, want 0", got)
	}
	if got := len(compiled.ImportedMemories()); got != 0 {
		t.Errorf("imported memories = %d, want 0", got)
	}
}

// A smoke parse: the module must run and emit a v2 wire document. Full task
// extraction is covered by the decoder tests in phase 1.
func TestSmokeParse(t *testing.T) {
	ctx := context.Background()
	lutez, err := NewLutez(ctx)
	if err != nil {
		t.Fatalf("NewLutez: %v", err)
	}
	defer func() { _ = lutez.Close() }()

	abi, err := lutez.ABI(ctx)
	if err != nil {
		t.Fatalf("ABI: %v", err)
	}
	if int(abi) != lutezABI {
		t.Errorf("ABI = %d, want %d", abi, lutezABI)
	}
	wire, err := lutez.WireFormat(ctx)
	if err != nil {
		t.Fatalf("WireFormat: %v", err)
	}
	if int(wire) != lutezWireFormat {
		t.Errorf("wire format = %d, want %d", wire, lutezWireFormat)
	}

	for _, md := range []string{"# hi\n", "- [ ] one\n- [x] two\n", "", "no tasks here\n"} {
		ast, err := lutez.Parse(ctx, []byte(md))
		if err != nil {
			t.Fatalf("Parse(%q): %v", md, err)
		}
		if len(ast) < 40 {
			t.Fatalf("Parse(%q): AST is %d bytes, header needs 40", md, len(ast))
		}
		if string(ast[0:8]) != "LUTEAST1" {
			t.Errorf("Parse(%q): magic = %q, want LUTEAST1", md, ast[0:8])
		}
		if v := binary.LittleEndian.Uint32(ast[8:12]); v != lutezWireFormat {
			t.Errorf("Parse(%q): format_version = %d, want %d", md, v, lutezWireFormat)
		}
		if n := binary.LittleEndian.Uint32(ast[16:20]); n == 0 {
			t.Errorf("Parse(%q): node_count = 0, want >= 1", md)
		}
	}
}

// An empty document still parses (it has a root node); a parse failure must
// surface as an error rather than an empty AST that looks like "no tasks".
func TestParseEmptyDocument(t *testing.T) {
	ctx := context.Background()
	lutez, err := NewLutez(ctx)
	if err != nil {
		t.Fatalf("NewLutez: %v", err)
	}
	defer func() { _ = lutez.Close() }()

	ast, err := lutez.Parse(ctx, nil)
	if err != nil {
		t.Fatalf("Parse(nil): %v", err)
	}
	if len(ast) < 40 || string(ast[0:8]) != "LUTEAST1" {
		t.Fatalf("Parse(nil) produced %d bytes, not a wire document", len(ast))
	}
	if n := binary.LittleEndian.Uint32(ast[16:20]); n < 1 {
		t.Errorf("node_count = %d, want the document root at least", n)
	}
}
