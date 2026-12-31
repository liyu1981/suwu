package lsp

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeExec creates an executable file at path (parents included).
func fakeExec(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func errNotFound(string) (string, error) { return "", errors.New("not found") }

func TestToolsForRequires(t *testing.T) {
	if got := toolsForRequires("Rust toolchain"); len(got) != 2 || got[0] != ToolRustc || got[1] != ToolCargo {
		t.Errorf(`toolsForRequires("Rust toolchain") = %v`, got)
	}
	if got := toolsForRequires("Go SDK 1.22+"); len(got) != 1 || got[0] != ToolGo {
		t.Errorf(`toolsForRequires("Go SDK 1.22+") = %v`, got)
	}
	if got := toolsForRequires("Zig"); len(got) != 1 || got[0] != ToolZig {
		t.Errorf(`toolsForRequires("Zig") = %v`, got)
	}
	// Unknown strings stay permissive: the check is a display hint.
	if got := toolsForRequires("Something else"); got != nil {
		t.Errorf(`toolsForRequires("Something else") = %v, want nil`, got)
	}
}

func TestVersionLess(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"1.9.0", "1.27.4", true},   // numeric per segment, not lexicographic
		{"1.27.4", "1.9.0", false},  //
		{"1.27", "1.27.4", true},    // prefix sorts first
		{"1.27.4", "1.27.4", false}, // equal is not less
		{"stable", "1.0.0", false},  // non-numeric lexicographic
	}
	for _, c := range cases {
		if got := versionLess(c.a, c.b); got != c.want {
			t.Errorf("versionLess(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

func TestResolveToolPathWins(t *testing.T) {
	r := &resolver{
		lookPath: func(key string) (string, error) {
			if key == ToolGo {
				return "/somewhere/on/path/go", nil
			}
			return "", errors.New("not found")
		},
		home:       t.TempDir(),
		systemDirs: nil,
	}
	got := r.resolve(ToolGo)
	if got.Source != ToolSourcePath || got.Path != "/somewhere/on/path/go" {
		t.Errorf("resolve(go) = %+v, want PATH source", got)
	}
}

func TestResolveToolProbesHome(t *testing.T) {
	home := t.TempDir()
	fakeExec(t, filepath.Join(home, ".cargo", "bin", "rustc"))
	// Two asdf golang versions: the newer one must win despite sorting later
	// lexicographically.
	fakeExec(t, filepath.Join(home, ".asdf", "installs", "golang", "1.9.0", "go", "bin", "go"))
	fakeExec(t, filepath.Join(home, ".asdf", "installs", "golang", "1.27.4", "go", "bin", "go"))
	// zig uses the plain bin/ layout.
	fakeExec(t, filepath.Join(home, ".asdf", "installs", "zig", "0.17.0", "bin", "zig"))
	r := &resolver{lookPath: errNotFound, home: home, systemDirs: nil}

	got := r.resolve(ToolRustc)
	if got.Source != ToolSourceDetected || got.Path != filepath.Join(home, ".cargo", "bin", "rustc") {
		t.Errorf("resolve(rustc) = %+v", got)
	}
	got = r.resolve(ToolGo)
	if got.Source != ToolSourceDetected || got.Path != filepath.Join(home, ".asdf", "installs", "golang", "1.27.4", "go", "bin", "go") {
		t.Errorf("resolve(go) picked %+v, want the 1.27.4 tree", got)
	}
	got = r.resolve(ToolZig)
	if got.Source != ToolSourceDetected || got.Path != filepath.Join(home, ".asdf", "installs", "zig", "0.17.0", "bin", "zig") {
		t.Errorf("resolve(zig) = %+v", got)
	}
}

func TestResolveToolSkipsInertFiles(t *testing.T) {
	home := t.TempDir()
	// Not executable: must not count.
	cargo := filepath.Join(home, ".cargo", "bin", "cargo")
	if err := os.MkdirAll(filepath.Dir(cargo), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cargo, []byte("nope"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Dangling symlink: must not count.
	zigLink := filepath.Join(home, ".local", "bin", "zig")
	if err := os.MkdirAll(filepath.Dir(zigLink), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, "nowhere", "zig"), zigLink); err != nil {
		t.Fatal(err)
	}
	r := &resolver{lookPath: errNotFound, home: home, systemDirs: nil}

	if got := r.resolve(ToolCargo); got.Source != ToolSourceMissing {
		t.Errorf("resolve(cargo) = %+v, want missing (non-executable)", got)
	}
	if got := r.resolve(ToolZig); got.Source != ToolSourceMissing {
		t.Errorf("resolve(zig) = %+v, want missing (dangling symlink)", got)
	}
}

func TestResolveToolMissingIsHermetic(t *testing.T) {
	r := &resolver{lookPath: errNotFound, home: t.TempDir(), systemDirs: nil}
	for _, key := range []string{ToolRustc, ToolCargo, ToolGo, ToolZig} {
		if got := r.resolve(key); got.Source != ToolSourceMissing || got.Path != "" {
			t.Errorf("resolve(%s) = %+v, want missing", key, got)
		}
	}
}

func TestResolveToolsDedupes(t *testing.T) {
	// Entry count and keys do not depend on resolution success, so this is
	// hermetic even though resolveTools goes through the real environment.
	got := resolveTools([]string{"Rust toolchain", "Rust toolchain", "Go SDK 1.22+"}, nil)
	if len(got) != 3 || got[0].Key != ToolRustc || got[1].Key != ToolCargo || got[2].Key != ToolGo {
		t.Errorf("resolveTools dedup = %+v", got)
	}
	if tools := resolveTools([]string{"Unrecognised thing"}, nil); tools != nil {
		t.Errorf("unknown prerequisite should yield no tools, got %+v", tools)
	}
}

func TestStatusesIncludeTools(t *testing.T) {
	dataDir := testDataDir(t)
	cat := &Catalog{Servers: []Server{{
		Name: "rs-gopls", Version: "0.1.4", Bin: "gopls", Languages: []string{"go"},
		Requires: []string{"Go SDK 1.22+"},
		Platforms: map[string]Platform{
			"linux-amd64": {Archive: ArchiveTarGz, URL: "https://example.test/x", SHA256: strings.Repeat("a", 64)},
		},
	}}}
	list, err := Statuses(cat, "linux", "amd64", dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("unexpected statuses: %+v", list)
	}
	if len(list[0].Tools) != 1 || list[0].Tools[0].Key != ToolGo {
		t.Errorf("tools = %+v, want one go entry", list[0].Tools)
	}
}

func TestToolsResolved(t *testing.T) {
	if !toolsResolved(nil) {
		t.Error("empty tool list should count as resolved")
	}
	ok := []ToolResolution{{Key: ToolGo, Source: ToolSourceDetected}}
	if !toolsResolved(ok) {
		t.Error("all-detected should be resolved")
	}
	bad := append(ok, ToolResolution{Key: ToolZig, Source: ToolSourceMissing})
	if toolsResolved(bad) {
		t.Error("one missing should fail")
	}
}

func TestResolveToolOverridePrecedence(t *testing.T) {
	home := t.TempDir()
	userGo := filepath.Join(home, "user", "go")
	fakeExec(t, userGo)
	pathGo := filepath.Join(home, "pathbin", "go")
	fakeExec(t, pathGo)

	newR := func(overrides map[string]string) *resolver {
		return &resolver{
			lookPath:   func(string) (string, error) { return pathGo, nil },
			home:       home,
			systemDirs: nil,
			overrides:  overrides,
		}
	}

	// The user override wins over PATH.
	got := newR(map[string]string{ToolGo: userGo}).resolve(ToolGo)
	if got.Source != ToolSourceUser || got.Path != userGo {
		t.Errorf("resolve(go) = %+v, want the user override", got)
	}
	// A rotted override falls through to PATH instead of failing the row.
	got = newR(map[string]string{ToolGo: filepath.Join(home, "gone")}).resolve(ToolGo)
	if got.Source != ToolSourcePath || got.Path != pathGo {
		t.Errorf("resolve(go) = %+v, want fallthrough to PATH", got)
	}
}

func TestResolveToolEnvOverride(t *testing.T) {
	home := t.TempDir()
	envGo := filepath.Join(home, "env", "go")
	fakeExec(t, envGo)
	t.Setenv("SUWU_GO", envGo)
	r := &resolver{
		lookPath:   func(string) (string, error) { return "", errors.New("not found") },
		home:       home,
		systemDirs: nil,
	}
	got := r.resolve(ToolGo)
	if got.Source != ToolSourceEnv || got.Path != envGo {
		t.Errorf("resolve(go) = %+v, want the env override", got)
	}
	// An invalid env value falls through instead of poisoning resolution.
	t.Setenv("SUWU_GO", "relative/nope")
	if got := r.resolve(ToolGo); got.Source != ToolSourceMissing {
		t.Errorf("resolve(go) = %+v, want missing after invalid env", got)
	}
}

func TestStatusesHonoursToolpathOverrides(t *testing.T) {
	dataDir := testDataDir(t)
	userGo := filepath.Join(t.TempDir(), "go")
	fakeExec(t, userGo)
	if _, err := SaveToolOverrides(dataDir, map[string]string{ToolGo: userGo}); err != nil {
		t.Fatal(err)
	}
	cat := &Catalog{Servers: []Server{{
		Name: "rs-gopls", Version: "0.1.4", Bin: "gopls", Languages: []string{"go"},
		Requires: []string{"Go SDK 1.22+"},
		Platforms: map[string]Platform{
			"linux-amd64": {Archive: ArchiveTarGz, URL: "https://example.test/x", SHA256: strings.Repeat("a", 64)},
		},
	}}}
	list, err := Statuses(cat, "linux", "amd64", dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(list[0].Tools) != 1 {
		t.Fatalf("tools = %+v", list[0].Tools)
	}
	if list[0].Tools[0].Source != ToolSourceUser || list[0].Tools[0].Path != userGo {
		t.Errorf("tools = %+v, want the stored override", list[0].Tools)
	}
	if !list[0].RequiresMet {
		t.Error("resolved override should satisfy the prerequisite")
	}
}

func lookupEnvVar(t *testing.T, env []string, key string) (string, bool) {
	t.Helper()
	prefix := key + "="
	for _, e := range env {
		if strings.HasPrefix(e, prefix) {
			return strings.TrimPrefix(e, prefix), true
		}
	}
	return "", false
}

func TestChildEnvPrependsToolDirs(t *testing.T) {
	base := []string{"HOME=/home/x", "PATH=/usr/bin:/bin"}
	tools := []ToolResolution{
		{Key: ToolGo, Path: "/opt/toolchains/go/bin/go", Source: ToolSourceDetected},
		{Key: ToolRustc, Path: "/home/x/.cargo/bin/rustc", Source: ToolSourceUser},
		{Key: ToolCargo, Path: "/home/x/.cargo/bin/cargo", Source: ToolSourceDetected}, // same dir: deduped
		{Key: ToolZig, Source: ToolSourceMissing},                                      // skipped
	}
	env := childEnv(base, tools, "/home/x")
	sep := string(os.PathListSeparator)
	got, ok := lookupEnvVar(t, env, "PATH")
	if !ok {
		t.Fatal("PATH vanished")
	}
	want := "/opt/toolchains/go/bin" + sep + "/home/x/.cargo/bin" + sep + "/usr/bin:/bin"
	if got != want {
		t.Errorf("PATH = %q, want %q", got, want)
	}
	if _, ok := lookupEnvVar(t, env, "ASDF_DATA_DIR"); ok {
		t.Error("ASDF_DATA_DIR set without a shim")
	}
}

func TestChildEnvWithoutPATHAppends(t *testing.T) {
	env := childEnv([]string{"HOME=/x"}, []ToolResolution{
		{Key: ToolGo, Path: "/a/b/go", Source: ToolSourcePath},
	}, "/x")
	got, ok := lookupEnvVar(t, env, "PATH")
	if !ok || got != "/a/b" {
		t.Errorf("PATH = %q (found %v), want /a/b", got, ok)
	}
}

func TestChildEnvShimSetsAsdfDataDir(t *testing.T) {
	home := t.TempDir()
	shim := filepath.Join(home, ".asdf", "shims", "go")
	base := []string{"PATH=/usr/bin", "ASDF_DATA_DIR=/old"}
	env := childEnv(base, []ToolResolution{
		{Key: ToolGo, Path: shim, Source: ToolSourcePath},
	}, home)
	got, ok := lookupEnvVar(t, env, "ASDF_DATA_DIR")
	if !ok || got != filepath.Join(home, ".asdf") {
		t.Errorf("ASDF_DATA_DIR = %q (found %v), want %q", got, ok, filepath.Join(home, ".asdf"))
	}
	// The replaced entry must not be duplicated.
	count := 0
	for _, e := range env {
		if strings.HasPrefix(e, "ASDF_DATA_DIR=") {
			count++
		}
	}
	if count != 1 {
		t.Errorf("ASDF_DATA_DIR appears %d times", count)
	}
	gotPath, _ := lookupEnvVar(t, env, "PATH")
	if !strings.HasPrefix(gotPath, filepath.Join(home, ".asdf", "shims")+string(os.PathListSeparator)) {
		t.Errorf("PATH = %q, want the shims dir first", gotPath)
	}
}
