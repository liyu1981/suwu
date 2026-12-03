package todomd

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

// The vendored lutez release (see lutez/lock.json for the pin). Only the module
// is embedded; the licences stay beside the source and in the project notices.
//
//go:embed lutez/lutez.wasm
var lutezWASM []byte

//go:embed lutez/lock.json
var lutezLockJSON []byte

// lutezABI is the C/WASM ABI this package was written against. lutez bumps it
// for any binary-incompatible change, so a mismatch must fail loudly rather
// than mis-read a document.
const lutezABI = 3

// lutezWireFormat is the AST wire version the decoder understands.
const lutezWireFormat = 2

// LutezPin is the vendored release, read from the embedded lock file.
type LutezPin struct {
	Release           string `json:"release"`
	AssetSHA256       string `json:"-"`
	ABIVersion        int    `json:"abiVersion"`
	WireFormatVersion int    `json:"wireFormatVersion"`
	LibraryVersion    string `json:"libraryVersion"`
	License           string `json:"license"`
	WasmSHA256        string `json:"-"`
	WasmBytes         int    `json:"-"`
}

type lockAsset struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	Bytes  int    `json:"bytes"`
	SHA256 string `json:"sha256"`
}

type lockWasm struct {
	File    string `json:"file"`
	Bytes   int    `json:"bytes"`
	SHA256  string `json:"sha256"`
	Imports int    `json:"imports"`
}

type lutezLock struct {
	Release           string    `json:"release"`
	ReleasedAt        string    `json:"releasedAt"`
	Asset             lockAsset `json:"asset"`
	Wasm              lockWasm  `json:"wasm"`
	ABIVersion        int       `json:"abiVersion"`
	WireFormatVersion int       `json:"wireFormatVersion"`
	LibraryVersion    string    `json:"libraryVersion"`
	License           string    `json:"license"`
	Note              string    `json:"note"`
}

// Pin returns the release the embedded module came from.
func Pin() (LutezPin, error) {
	var lock lutezLock
	if err := json.Unmarshal(lutezLockJSON, &lock); err != nil {
		return LutezPin{}, fmt.Errorf("lutez: read lock: %w", err)
	}
	return LutezPin{
		Release:           lock.Release,
		AssetSHA256:       lock.Asset.SHA256,
		ABIVersion:        lock.ABIVersion,
		WireFormatVersion: lock.WireFormatVersion,
		LibraryVersion:    lock.LibraryVersion,
		License:           lock.License,
		WasmSHA256:        lock.Wasm.SHA256,
		WasmBytes:         lock.Wasm.Bytes,
	}, nil
}

// Wasm returns the vendored module bytes, for verification tests and for
// loading into a runtime. Callers must not mutate the result.
func Wasm() []byte { return lutezWASM }

// Lock returns the full parsed lock file, including asset pins the tests use.
func Lock() (lutezLock, error) {
	var lock lutezLock
	if err := json.Unmarshal(lutezLockJSON, &lock); err != nil {
		return lutezLock{}, fmt.Errorf("lutez: read lock: %w", err)
	}
	return lock, nil
}

// Lutez owns one compiled lutez module. It is safe for concurrent use: the
// parser is reentrant and this package serialises calls so two parses cannot
// interleave on the shared linear memory.
type Lutez struct {
	rt       wazero.Runtime
	compiled wazero.CompiledModule
	// probe is a long-lived instance used for the version exports; parses use
	// their own instance so a document handle never outlives its parse.
	probe api.Module

	mu   sync.Mutex
	next int
}

// NewLutez compiles the embedded module and refuses anything that is not the
// ABI/wire pair this package reads.
func NewLutez(ctx context.Context) (*Lutez, error) {
	rt := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfig())
	compiled, err := rt.CompileModule(ctx, lutezWASM)
	if err != nil {
		_ = rt.Close(ctx)
		return nil, fmt.Errorf("lutez: compile: %w", err)
	}
	if len(compiled.ImportedFunctions()) > 0 || len(compiled.ImportedMemories()) > 0 {
		_ = compiled.Close(ctx)
		_ = rt.Close(ctx)
		return nil, fmt.Errorf("lutez: module has %d imports, want 0",
			len(compiled.ImportedFunctions())+len(compiled.ImportedMemories()))
	}
	probe, err := rt.InstantiateModule(ctx, compiled, wazero.NewModuleConfig().WithName("lutez-probe"))
	if err != nil {
		_ = compiled.Close(ctx)
		_ = rt.Close(ctx)
		return nil, fmt.Errorf("lutez: instantiate: %w", err)
	}
	l := &Lutez{rt: rt, compiled: compiled, probe: probe}
	if err := l.verify(ctx); err != nil {
		_ = l.Close()
		return nil, err
	}
	return l, nil
}

func (l *Lutez) verify(ctx context.Context) error {
	if v, err := callU32(ctx, l.probe, "lutez_abi_version"); err != nil {
		return fmt.Errorf("lutez: probe abi: %w", err)
	} else if int(v) != lutezABI {
		return fmt.Errorf("lutez: ABI %d, this build reads %d", v, lutezABI)
	}
	if v, err := callU32(ctx, l.probe, "lutez_wire_format_version"); err != nil {
		return fmt.Errorf("lutez: probe wire format: %w", err)
	} else if int(v) != lutezWireFormat {
		return fmt.Errorf("lutez: wire format %d, this build reads %d", v, lutezWireFormat)
	}
	return nil
}

// ABI and WireFormat report the versions the embedded module advertises.
func (l *Lutez) ABI(ctx context.Context) (uint32, error) {
	return callU32(ctx, l.probe, "lutez_abi_version")
}

func (l *Lutez) WireFormat(ctx context.Context) (uint32, error) {
	return callU32(ctx, l.probe, "lutez_wire_format_version")
}

// Close releases the runtime.
func (l *Lutez) Close() error {
	ctx := context.Background()
	if l.probe != nil {
		_ = l.probe.Close(ctx)
	}
	err := l.rt.Close(ctx)
	if l.compiled != nil {
		if cerr := l.compiled.Close(ctx); err == nil {
			err = cerr
		}
	}
	return err
}

// Parse runs one document through lutez and returns the wire-format AST bytes
// (format v2). The bytes are a copy: the caller owns them and the document
// handle is already freed.
func (l *Lutez) Parse(ctx context.Context, markdown []byte) ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	mod, err := l.rt.InstantiateModule(ctx, l.compiled, wazero.NewModuleConfig().WithName(fmt.Sprintf("lutez-doc-%d", l.next)))
	if err != nil {
		return nil, fmt.Errorf("lutez: instantiate: %w", err)
	}
	l.next++
	defer func() { _ = mod.Close(ctx) }()

	return parseWith(ctx, mod, markdown)
}

// parseWith performs one parse on mod and frees every handle it allocated.
func parseWith(ctx context.Context, mod api.Module, markdown []byte) ([]byte, error) {
	alloc, err := u32Fn(mod, "lutez_alloc")
	if err != nil {
		return nil, err
	}
	free, err := u32Fn(mod, "lutez_free")
	if err != nil {
		return nil, err
	}

	var mdPtr uint32
	if len(markdown) > 0 {
		res, err := alloc.Call(ctx, uint64(len(markdown)))
		if err != nil {
			return nil, fmt.Errorf("lutez: alloc: %w", err)
		}
		mdPtr = api.DecodeU32(res[0])
		if mdPtr == 0 {
			return nil, fmt.Errorf("lutez: out of memory allocating %d bytes", len(markdown))
		}
		if !mod.Memory().Write(mdPtr, markdown) {
			return nil, fmt.Errorf("lutez: write input out of bounds")
		}
	}
	if mdPtr != 0 {
		defer func() { _, _ = free.Call(ctx, uint64(mdPtr), uint64(len(markdown))) }()
	}

	parseFn, err := u32Fn(mod, "lutez_parse")
	if err != nil {
		return nil, err
	}
	res, err := parseFn.Call(ctx, uint64(mdPtr), uint64(len(markdown)), 0)
	if err != nil {
		return nil, fmt.Errorf("lutez: parse: %w", err)
	}
	handle := api.DecodeU32(res[0])
	if handle == 0xFFFFFFFF {
		return nil, fmt.Errorf("lutez: parse failed: %s", lastError(ctx, mod))
	}

	astFn, err := u64Fn(mod, "lutez_doc_ast")
	if err != nil {
		return nil, err
	}
	packed, err := astFn.Call(ctx, uint64(handle))
	if err != nil {
		return nil, fmt.Errorf("lutez: doc ast: %w", err)
	}
	ptr := uint32(packed[0] >> 32)
	length := uint32(packed[0])
	if length == 0 {
		return nil, fmt.Errorf("lutez: empty AST")
	}
	raw, ok := mod.Memory().Read(ptr, length)
	if !ok {
		return nil, fmt.Errorf("lutez: AST %d bytes at %#x out of wasm memory", length, ptr)
	}
	out := make([]byte, length)
	copy(out, raw)

	if freeFn, err := u64Fn(mod, "lutez_doc_free"); err == nil {
		_, _ = freeFn.Call(ctx, uint64(handle))
	} else {
		return nil, err
	}
	return out, nil
}

// lastError reads the thread-local error message after a failed parse.
func lastError(ctx context.Context, mod api.Module) string {
	fn, err := u64Fn(mod, "lutez_last_error_ptr")
	if err != nil {
		return "unknown"
	}
	res, err := fn.Call(ctx)
	if err != nil || len(res) == 0 {
		return "unknown"
	}
	packed := res[0]
	ptr := uint32(packed >> 32)
	length := uint32(packed)
	if length == 0 || length > 1<<20 {
		return "unknown"
	}
	raw, ok := mod.Memory().Read(ptr, length)
	if !ok {
		return "unknown"
	}
	return string(bytes.TrimSpace(raw))
}

func u32Fn(mod api.Module, name string) (api.Function, error) {
	fn := mod.ExportedFunction(name)
	if fn == nil {
		return nil, fmt.Errorf("lutez: no export %q", name)
	}
	return fn, nil
}

func u64Fn(mod api.Module, name string) (api.Function, error) {
	fn := mod.ExportedFunction(name)
	if fn == nil {
		return nil, fmt.Errorf("lutez: no export %q", name)
	}
	return fn, nil
}

func callU32(ctx context.Context, mod api.Module, name string) (uint32, error) {
	fn, err := u32Fn(mod, name)
	if err != nil {
		return 0, err
	}
	res, err := fn.Call(ctx)
	if err != nil {
		return 0, fmt.Errorf("lutez: %s: %w", name, err)
	}
	if len(res) == 0 {
		return 0, fmt.Errorf("lutez: %s returned nothing", name)
	}
	return api.DecodeU32(res[0]), nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return fmt.Sprintf("%x", sum)
}

// VerifyPin hashes the embedded module against the lock file. Tests and the
// build check call it so a stale vendored artifact cannot ship.
func VerifyPin() error {
	lock, err := Lock()
	if err != nil {
		return err
	}
	sum := sha256Hex(lutezWASM)
	if sum != lock.Wasm.SHA256 {
		return fmt.Errorf("lutez: vendored wasm sha256 %s, lock says %s", sum, lock.Wasm.SHA256)
	}
	if len(lutezWASM) != lock.Wasm.Bytes {
		return fmt.Errorf("lutez: vendored wasm is %d bytes, lock says %d", len(lutezWASM), lock.Wasm.Bytes)
	}
	if lock.ABIVersion != lutezABI {
		return fmt.Errorf("lutez: lock ABI %d, code reads %d", lock.ABIVersion, lutezABI)
	}
	if lock.WireFormatVersion != lutezWireFormat {
		return fmt.Errorf("lutez: lock wire format %d, code reads %d", lock.WireFormatVersion, lutezWireFormat)
	}
	if lock.Wasm.Imports != 0 {
		return fmt.Errorf("lutez: lock records %d imports, want 0", lock.Wasm.Imports)
	}
	return nil
}

// ReadLockFile reads the vendored lock from disk when the tests want to compare
// against the file rather than the embedded copy.
func ReadLockFile(dir string) (lutezLock, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "lock.json"))
	if err != nil {
		return lutezLock{}, err
	}
	var lock lutezLock
	if err := json.Unmarshal(raw, &lock); err != nil {
		return lutezLock{}, err
	}
	return lock, nil
}
