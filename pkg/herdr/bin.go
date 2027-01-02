package herdr

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"suwu/pkg/suwudir"
	"suwu/pkg/tools"
)

// Binary is a runnable herdr-core.
type Binary struct {
	Path    string
	Version string
}

// BinName is the executable's name inside the release archive. The installer
// only symlinks `hc` beside it, because some window managers already own that
// name; Suwu always runs the real one.
const BinName = "herdr-core"

// VersionFile records what was extracted, so a newer release re-extracts.
const VersionFile = "herdr-core.version"

var (
	resolveMu   sync.Mutex
	resolvedBin *Binary
)

// Resolve finds a usable herdr-core:
//
//	$SUWU_HC_BIN
//	<var dir>/bin/herdr-core        (managed; embedded extraction lives here)
//	herdr-core, then hc, on PATH    (a user install)
//	the embedded release tarball    (release builds, build tag hcbin)
//	the pinned release download     (verified by sha256)
//
// The result is cached for the process; a server restart picks up an update.
func Resolve() (Binary, error) {
	resolveMu.Lock()
	defer resolveMu.Unlock()
	if resolvedBin != nil {
		return *resolvedBin, nil
	}
	bin, err := resolveUncached()
	if err != nil {
		return Binary{}, err
	}
	resolvedBin = &bin
	return bin, nil
}

// ResetResolveCache forgets the cached binary (tests, after an install).
func ResetResolveCache() {
	resolveMu.Lock()
	resolvedBin = nil
	resolveMu.Unlock()
}

func resolveUncached() (Binary, error) {
	if p := strings.TrimSpace(os.Getenv("SUWU_HC_BIN")); p != "" {
		return describe(p)
	}

	managed, err := managedPath()
	if err == nil {
		if _, statErr := os.Stat(managed); statErr == nil {
			if bin, descErr := describe(managed); descErr == nil {
				// A managed copy from a different pin is upgraded in place; if
				// that is not possible (no embedded archive, offline) the copy we
				// have still works, and the API is additive-only.
				if pinned := PinnedVersion(); pinned == "" || bin.Version == pinned {
					return bin, nil
				}
				if len(embeddedTarball()) > 0 {
					if err := installRelease(embeddedTarball(), managed); err == nil {
						return describe(managed)
					}
				}
				return bin, nil
			}
		}
	}

	for _, name := range []string{BinName, "hc"} {
		if p, lookErr := exec.LookPath(name); lookErr == nil {
			if bin, descErr := describe(p); descErr == nil {
				return bin, nil
			}
		}
	}

	if managed != "" {
		if data := embeddedTarball(); len(data) > 0 {
			if err := installRelease(data, managed); err == nil {
				_ = os.WriteFile(filepath.Join(filepath.Dir(managed), VersionFile), []byte(PinnedVersion()+"\n"), 0o644)
				return describe(managed)
			}
		}
		if err := downloadPinned(context.Background(), managed); err == nil {
			return describe(managed)
		}
	}

	return Binary{}, errors.New("herdr-core not found: install hc (https://herdr.dev/core/) or set SUWU_HC_BIN")
}

// ManagedDir is where Suwu keeps tools it downloaded or extracted.
func ManagedDir() (string, error) {
	dir, err := suwudir.DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "bin"), nil
}

func managedPath() (string, error) {
	dir, err := ManagedDir()
	if err != nil {
		return "", err
	}
	// Windows executables carry .exe; CreateProcess would append it anyway,
	// but the managed-copy check (os.Stat) needs the real name.
	name := BinName
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(dir, name), nil
}

// describe runs --version and parses "hc 0.1.21".
func describe(path string) (Binary, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, abs, "--version").Output()
	if err != nil {
		return Binary{}, fmt.Errorf("herdr: %s --version: %w", abs, err)
	}
	version := strings.TrimSpace(string(out))
	version = strings.TrimPrefix(version, "hc ")
	version = strings.TrimSpace(strings.SplitN(version, "\n", 2)[0])
	return Binary{Path: abs, Version: version}, nil
}

// archiveNames are the files extracted from a herdr-core release archive into
// the managed dir. Windows releases are zips carrying herdr-core.exe plus
// Microsoft's ConPTY beside it (conpty\conpty.dll and conpty\x64\
// OpenConsole.exe — the same mechanism suwu's own ConPTY backend uses);
// unix releases carry the bare binary (the macOS archive also holds a .app
// bundle, whose inner binary is skipped by matching the plain name first).
func archiveNames() []string {
	if runtime.GOOS == "windows" {
		return []string{BinName + ".exe", "conpty/conpty.dll", "conpty/x64/OpenConsole.exe"}
	}
	return []string{BinName}
}

// installRelease extracts a herdr-core release archive into dest's directory.
// The archive is a tar.gz on linux/darwin and a zip on Windows, so the format
// is detected from the magic bytes rather than a file name. Each declared file
// is written atomically.
func installRelease(data []byte, dest string) error {
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	names := archiveNames()
	bodies := make(map[string][]byte, len(names))
	match := func(member string, body []byte) {
		for _, name := range names {
			if _, ok := bodies[name]; ok {
				continue
			}
			// Exact relative path wins; a base-name match accepts archives
			// that nest the file (the macOS .app bundle does too).
			if member != name && filepath.Base(member) != filepath.Base(name) {
				continue
			}
			bodies[name] = body
			break
		}
	}
	if len(data) > 1 && data[0] == 'P' && data[1] == 'K' {
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return fmt.Errorf("herdr: open archive: %w", err)
		}
		for _, f := range zr.File {
			if f.FileInfo().IsDir() || !f.Mode().IsRegular() {
				continue
			}
			rc, err := f.Open()
			if err != nil {
				return fmt.Errorf("herdr: %s: %w", f.Name, err)
			}
			body, err := io.ReadAll(rc)
			rc.Close()
			if err != nil {
				return fmt.Errorf("herdr: read %s: %w", f.Name, err)
			}
			match(f.Name, body)
		}
	} else {
		gz, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return fmt.Errorf("herdr: open archive: %w", err)
		}
		tr := tar.NewReader(gz)
		for {
			hdr, err := tr.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				_ = gz.Close()
				return fmt.Errorf("herdr: read archive: %w", err)
			}
			if hdr.Typeflag != tar.TypeReg {
				continue
			}
			body, err := io.ReadAll(tr)
			if err != nil {
				_ = gz.Close()
				return fmt.Errorf("herdr: read %s: %w", hdr.Name, err)
			}
			match(hdr.Name, body)
		}
		_ = gz.Close()
	}
	for _, name := range names {
		body, ok := bodies[name]
		if !ok {
			return fmt.Errorf("herdr: %s not found in archive", name)
		}
		target := filepath.Join(dir, filepath.FromSlash(name))
		if parent := filepath.Dir(target); parent != dir {
			if err := os.MkdirAll(parent, 0o700); err != nil {
				return err
			}
		}
		if err := writeExecutable(target, body); err != nil {
			return err
		}
	}
	return nil
}

// writeExecutable writes atomically: a running binary keeps its inode, and a
// half-copied one is never executed.
func writeExecutable(dest string, body []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".herdr-core-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(body); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o755); err != nil {
		return err
	}
	return os.Rename(tmpName, dest)
}

// Lock is the pinned release this build was made against.
type Lock struct {
	Version string                `json:"version"`
	Targets map[string]LockTarget `json:"targets"`
}

// LockTarget is one platform's archive.
type LockTarget struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
}

// CatalogName is the tool name herdr-core is pinned under in tools/catalog.json.
// One catalog means the engine a build embeds, the archive a server downloads
// and the tool the settings page installs are always the same version.
const CatalogName = "herdr-core"

// PinnedLock returns this build's herdr-core pins, read from the embedded tool
// catalog.
func PinnedLock() (Lock, error) {
	c, err := tools.Builtin()
	if err != nil {
		return Lock{}, fmt.Errorf("herdr: catalog: %w", err)
	}
	t, ok := c.Find(CatalogName)
	if !ok {
		return Lock{}, fmt.Errorf("herdr: catalog has no %s entry", CatalogName)
	}
	lock := Lock{Version: t.Version, Targets: make(map[string]LockTarget, len(t.Platforms))}
	for key, p := range t.Platforms {
		lock.Targets[key] = LockTarget{URL: p.URL, SHA256: p.SHA256}
	}
	return lock, nil
}

// PinnedVersion is the release this build expects.
func PinnedVersion() string {
	lock, err := PinnedLock()
	if err != nil {
		return ""
	}
	return lock.Version
}

// downloadPinned fetches this platform's archive, verifies its sha256 and
// installs BinName at dest.
func downloadPinned(ctx context.Context, dest string) error {
	lock, err := PinnedLock()
	if err != nil {
		return err
	}
	target, ok := lock.Targets[platformKey()]
	if !ok {
		return fmt.Errorf("herdr: no pinned build for %s", platformKey())
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.URL, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("herdr: download: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("herdr: download: %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return fmt.Errorf("herdr: download: %w", err)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != target.SHA256 {
		return errors.New("herdr: download checksum mismatch")
	}
	if err := installRelease(data, dest); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(filepath.Dir(dest), VersionFile), []byte(lock.Version+"\n"), 0o644)
}

// platformKey is the catalog's <goos>-<goarch> key, the same one the tools
// installer resolves with.
func platformKey() string { return tools.PlatformKey(runtime.GOOS, runtime.GOARCH) }
