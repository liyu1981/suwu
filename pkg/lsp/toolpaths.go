package lsp

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// The toolpaths store holds user overrides for toolchain binary locations —
// "rustc lives here, not wherever auto-detection guessed". It exists because
// the daemon normally runs under systemd with a minimal PATH, and because
// detection is a guess: version managers keep several toolchains around and
// the newest one is not always the one you want.
//
// Storage follows the Baikal tab store (docs/lsp_toolchain_resolution_plan.md
// §2): one small JSON file under the data directory, written atomically,
// last writer wins.
const toolpathsSchema = 1

func toolpathsFile(dataDir string) string {
	return filepath.Join(dataDir, "lsp-toolpaths.json")
}

// KnownTool reports whether key is a toolchain binary this build resolves.
func KnownTool(key string) bool {
	_, ok := vmAliases[key]
	return ok
}

// LoadToolOverrides returns the stored overrides. A missing file yields nil;
// a corrupt or foreign-schema file also yields nil, with a warning: a bad
// convenience file must not block the settings page or resolution.
func LoadToolOverrides(dataDir string) map[string]string {
	raw, err := os.ReadFile(toolpathsFile(dataDir))
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("reading LSP toolpath overrides failed", "error", err)
		}
		return nil
	}
	var f struct {
		Schema    int               `json:"schema"`
		Toolpaths map[string]string `json:"toolpaths"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		slog.Warn("LSP toolpath overrides are corrupt; ignoring", "error", err)
		return nil
	}
	if f.Schema != toolpathsSchema {
		slog.Warn("LSP toolpath overrides use an unknown schema; ignoring", "schema", f.Schema)
		return nil
	}
	return f.Toolpaths
}

// SaveToolOverrides validates every entry and writes the store atomically.
// The returned map is the normalised one actually saved (keys sorted, ~
// expanded); validation errors name the offending entry, and nothing is
// written when any entry fails.
func SaveToolOverrides(dataDir string, overrides map[string]string) (map[string]string, error) {
	keys := make([]string, 0, len(overrides))
	for k := range overrides {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	clean := make(map[string]string, len(overrides))
	for _, k := range keys {
		v, err := NormalizeToolpath(k, overrides[k])
		if err != nil {
			return nil, err
		}
		clean[k] = v
	}
	raw, err := json.MarshalIndent(
		struct {
			Schema    int               `json:"schema"`
			Toolpaths map[string]string `json:"toolpaths"`
		}{toolpathsSchema, clean},
		"", "  ",
	)
	if err != nil {
		return nil, err
	}
	raw = append(raw, '\n')
	if err := writeSmallFile(toolpathsFile(dataDir), raw); err != nil {
		return nil, err
	}
	return clean, nil
}

// NormalizeToolpath validates one override value: expand a leading ~, require
// an absolute path to an existing executable file. The key must be a known
// toolchain binary.
func NormalizeToolpath(key, value string) (string, error) {
	if !KnownTool(key) {
		return "", fmt.Errorf("unknown tool %q", key)
	}
	v := strings.TrimSpace(value)
	if v == "" {
		return "", fmt.Errorf("%s: path is empty", key)
	}
	if v == "~" || strings.HasPrefix(v, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("%s: cannot expand ~: %w", key, err)
		}
		v = filepath.Join(home, strings.TrimPrefix(v, "~"))
	}
	if !filepath.IsAbs(v) {
		return "", fmt.Errorf("%s: %q is not an absolute path", key, value)
	}
	info, err := os.Stat(v) // follows symlinks
	if err != nil {
		return "", fmt.Errorf("%s: %q does not exist", key, v)
	}
	if info.IsDir() || info.Mode()&0o111 == 0 {
		return "", fmt.Errorf("%s: %q is not an executable file", key, v)
	}
	return v, nil
}

// writeSmallFile writes raw to path atomically: a temp file in the same
// directory, fsync, then rename — the pattern pkg/server uses for the Baikal
// tab store.
func writeSmallFile(path string, raw []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".lsp-toolpaths-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}
