package lsp

import (
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Toolchain binary keys referenced by catalog `requires` strings. They live
// outside the server install dir: the servers shell out to them (gopls runs
// `go list`, rust-analyzer expands proc macros through cargo), so a minimal
// daemon PATH — the norm under the systemd user service — hides them unless
// they are resolved here. See docs/lsp_toolchain_resolution_plan.md.
const (
	ToolRustc = "rustc"
	ToolCargo = "cargo"
	ToolGo    = "go"
	ToolZig   = "zig"
)

// ToolSource records how a binary was resolved.
type ToolSource string

const (
	// ToolSourceUser means the toolpaths store pinned it (see toolpaths.go).
	ToolSourceUser ToolSource = "user"
	// ToolSourceEnv means a SUWU_<TOOL> env var pinned it.
	ToolSourceEnv ToolSource = "env"
	// ToolSourcePath means the binary was on the daemon's PATH.
	ToolSourcePath ToolSource = "path"
	// ToolSourceDetected means well-known install locations held it.
	ToolSourceDetected ToolSource = "detected"
	// ToolSourceMissing means nothing was found.
	ToolSourceMissing ToolSource = "missing"
)

// ToolResolution is one toolchain binary resolved against this machine.
type ToolResolution struct {
	Key    string     `json:"key"`
	Path   string     `json:"path"`
	Source ToolSource `json:"source"`
}

// toolsForRequires maps a catalog `requires` free-text string to toolchain
// keys. Unknown strings map to nothing: the prerequisite check is a display
// hint, so an unrecognised string stays "present" rather than blocking.
func toolsForRequires(requires string) []string {
	switch requires {
	case "Rust toolchain":
		// rust-analyzer wants cargo/rustc for proc-macro expansion and build
		// scripts, not just rustc alone.
		return []string{ToolRustc, ToolCargo}
	case "Go SDK 1.22+":
		return []string{ToolGo}
	case "Zig":
		return []string{ToolZig}
	default:
		return nil
	}
}

// resolveTools resolves the distinct tool keys referenced by a server's
// requires strings, in first-seen order, honouring the user's toolpath
// overrides.
func resolveTools(requires []string, overrides map[string]string) []ToolResolution {
	r := newResolver()
	r.overrides = overrides
	var out []ToolResolution
	seen := map[string]bool{}
	for _, req := range requires {
		for _, key := range toolsForRequires(req) {
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, r.resolve(key))
		}
	}
	return out
}

// toolsResolved reports whether every referenced toolchain binary was found.
// An empty list (no recognisable prerequisites) counts as resolved.
func toolsResolved(tools []ToolResolution) bool {
	for _, tool := range tools {
		if tool.Source == ToolSourceMissing {
			return false
		}
	}
	return true
}

// childEnv builds the environment for a language server process. The daemon
// normally runs under systemd with a minimal PATH, and servers shell out to
// their toolchain (gopls runs `go list`, rust-analyzer expands proc macros
// through cargo, zls asks zig for its stdlib), so the directories of the
// server's resolved toolchain binaries are prepended to PATH — user
// overrides and auto-detection included. When a resolved path is an asdf
// shim, ASDF_DATA_DIR is set so the shim can find its installs.
func childEnv(base []string, tools []ToolResolution, home string) []string {
	env := base
	var dirs []string
	shim := false
	for _, res := range tools {
		if res.Source == ToolSourceMissing || res.Path == "" {
			continue
		}
		dir := filepath.Dir(res.Path)
		if !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
		if strings.Contains(filepath.ToSlash(res.Path), "/.asdf/shims/") {
			shim = true
		}
	}
	if len(dirs) > 0 {
		sep := string(os.PathListSeparator)
		injected := strings.Join(dirs, sep)
		found := false
		for i, e := range env {
			if after, ok := strings.CutPrefix(e, "PATH="); ok {
				if after != "" {
					injected += sep + after
				}
				env[i] = "PATH=" + injected
				found = true
				break
			}
		}
		if !found {
			env = append(env, "PATH="+injected)
		}
	}
	if shim && home != "" {
		env = setEnvVar(env, "ASDF_DATA_DIR", filepath.Join(home, ".asdf"))
	}
	return env
}

// setEnvVar replaces an existing KEY= entry in place, or appends one.
func setEnvVar(env []string, key, value string) []string {
	prefix := key + "="
	for i, e := range env {
		if strings.HasPrefix(e, prefix) {
			env[i] = prefix + value
			return env
		}
	}
	return append(env, prefix+value)
}

// vmAliases are the version-manager directory names per tool: asdf calls Go
// "golang", mise calls it "go"; both call the Rust toolchain "rust".
var vmAliases = map[string][]string{
	ToolRustc: {"rust"},
	ToolCargo: {"rust"},
	ToolGo:    {"golang", "go"},
	ToolZig:   {"zig"},
}

// resolver is the seam tests poke at: a stubbed PATH lookup, an explicit home
// and no system directories keep probe tests hermetic.
type resolver struct {
	lookPath   func(string) (string, error)
	home       string
	systemDirs []string
	// overrides are the user's toolpath-store pins, keyed by tool.
	overrides map[string]string
}

// newResolver builds the resolver against the real environment.
func newResolver() *resolver {
	home, _ := os.UserHomeDir()
	return &resolver{
		lookPath: exec.LookPath,
		home:     home,
		systemDirs: []string{
			"/usr/local/bin",
			"/usr/bin",
			"/opt/homebrew/bin",
		},
	}
}

// ResolveTool finds a toolchain binary by key, without user overrides (env
// overrides still apply). Resolution never executes the binary: an entry on
// the daemon's PATH wins, then tool-native install locations, then version
// managers (newest version first), then system directories. Only then
// "missing".
func ResolveTool(key string) ToolResolution {
	return newResolver().resolve(key)
}

func (r *resolver) resolve(key string) ToolResolution {
	// 1. User override from the toolpaths store. A rotted override falls
	// through to auto-detection rather than failing the row.
	if p, ok := r.overrides[key]; ok {
		if isExecFile(p) {
			return ToolResolution{Key: key, Path: p, Source: ToolSourceUser}
		}
		slog.Warn("LSP toolpath override is no longer executable; ignoring",
			"tool", key, "path", p)
	}
	// 2. Env override (SUWU_RUSTC &c.) for scripted or headless setups.
	if v := os.Getenv("SUWU_" + strings.ToUpper(key)); v != "" {
		p, err := NormalizeToolpath(key, v)
		if err != nil {
			slog.Warn("ignoring invalid toolchain env override", "error", err)
		} else {
			return ToolResolution{Key: key, Path: p, Source: ToolSourceEnv}
		}
	}
	// 3. The daemon's PATH, then 4. well-known locations.
	if p, err := r.lookPath(key); err == nil && p != "" {
		return ToolResolution{Key: key, Path: p, Source: ToolSourcePath}
	}
	for _, cand := range r.candidates(key) {
		if isExecFile(cand) {
			return ToolResolution{Key: key, Path: cand, Source: ToolSourceDetected}
		}
	}
	return ToolResolution{Key: key, Source: ToolSourceMissing}
}

// candidates returns the probe list for a tool, best guess first. Home-relative
// entries are skipped when the home dir is unknown.
func (r *resolver) candidates(key string) []string {
	var out []string
	add := func(paths ...string) { out = append(out, paths...) }

	if r.home != "" {
		switch key {
		case ToolRustc, ToolCargo:
			add(filepath.Join(r.home, ".cargo", "bin", key))
			// rustup toolchains live under stable/beta/nightly or version dirs.
			add(globExecs(filepath.Join(r.home, ".rustup", "toolchains", "*", "bin", key))...)
		case ToolGo:
			for _, dir := range globVersionDirs(filepath.Join(r.home, "sdk", "go*")) {
				add(filepath.Join(dir, "bin", key))
			}
		}
		// Version managers: asdf, then mise. Newest version first.
		for _, root := range []string{
			filepath.Join(r.home, ".asdf", "installs"),
			filepath.Join(r.home, ".local", "share", "mise", "installs"),
		} {
			for _, alias := range vmAliases[key] {
				for _, vdir := range listVersionDirs(filepath.Join(root, alias)) {
					add(versionLayouts(vdir, key)...)
				}
			}
		}
	}

	switch key {
	case ToolRustc, ToolCargo:
		add(filepath.Join("/usr/local", "cargo", "bin", key))
	case ToolGo:
		add(filepath.Join("/usr/local", "go", "bin", key))
		for _, dir := range globVersionDirs(filepath.Join("/usr", "lib", "go*")) {
			add(filepath.Join(dir, "bin", key))
		}
	}
	// System dirs last; a binary there usually already won via PATH, but a
	// minimal daemon PATH skips that.
	for _, dir := range r.systemDirs {
		add(filepath.Join(dir, key))
	}
	return out
}

// versionLayouts are the per-version-directory layouts seen in the wild:
// bin/<bin> (zig, rust, mise), <bin> at the version root (some zig installs),
// packages/bin/<bin> (the asdf standard layout) and <plugin>/bin/<bin> (asdf's
// golang nests the SDK under go/).
func versionLayouts(vdir, key string) []string {
	globbed, _ := filepath.Glob(filepath.Join(vdir, "*", "bin", key))
	return append(
		[]string{
			filepath.Join(vdir, "bin", key),
			filepath.Join(vdir, key),
			filepath.Join(vdir, "packages", "bin", key),
		},
		globbed...,
	)
}

// globVersionDirs returns the directories matching a glob (e.g. ~/sdk/go*,
// /usr/lib/go*), newest version first.
func globVersionDirs(pattern string) []string {
	matches, err := filepath.Glob(pattern)
	if err != nil {
		return nil
	}
	var dirs []string
	for _, m := range matches {
		if info, err := os.Stat(m); err == nil && info.IsDir() {
			dirs = append(dirs, m)
		}
	}
	sortVersionDirsNewestFirst(dirs)
	return dirs
}

// listVersionDirs returns the subdirectories of a version-manager install
// root (e.g. ~/.asdf/installs/golang), newest version first.
func listVersionDirs(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var dirs []string
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, filepath.Join(dir, e.Name()))
		}
	}
	sortVersionDirsNewestFirst(dirs)
	return dirs
}

func sortVersionDirsNewestFirst(dirs []string) {
	sort.Slice(dirs, func(i, j int) bool {
		return versionLess(filepath.Base(dirs[i]), filepath.Base(dirs[j]))
	})
	slices.Reverse(dirs)
}

// globExecs returns the executable files matching a glob, in glob order.
func globExecs(pattern string) []string {
	matches, err := filepath.Glob(pattern)
	if err != nil {
		return nil
	}
	var out []string
	for _, m := range matches {
		if isExecFile(m) {
			out = append(out, m)
		}
	}
	return out
}

func isExecFile(p string) bool {
	// Stat follows symlinks, so a dangling link fails here rather than
	// counting as a hit.
	info, err := os.Stat(p)
	return err == nil && !info.IsDir() && info.Mode()&0o111 != 0
}

// versionLess compares dotted version strings numerically per segment
// ("1.27.4" beats "1.9.0"). Non-numeric segments compare lexicographically;
// a prefix sorts before longer versions ("1.27" < "1.27.4").
func versionLess(a, b string) bool {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) && i < len(bs); i++ {
		ai, aerr := strconv.Atoi(as[i])
		bi, berr := strconv.Atoi(bs[i])
		if aerr == nil && berr == nil {
			if ai != bi {
				return ai < bi
			}
			continue
		}
		if as[i] != bs[i] {
			return as[i] < bs[i]
		}
	}
	return len(as) < len(bs)
}
