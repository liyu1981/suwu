package lsp

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func hexSum(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// tgz builds a .tar.gz from name->body, with an optional prefix directory.
func tgz(t *testing.T, prefix string, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if prefix != "" {
		if err := tw.WriteHeader(&tar.Header{Name: prefix + "/", Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range files {
		hdr := &tar.Header{Name: prefix + "/" + name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func testDataDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	abs, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

func TestBuiltinCatalogParses(t *testing.T) {
	cat, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{
		"rust-analyzer": false,
		"ty":            false,
		"tsrs":          false,
		"rs-gopls":      false,
		"zls":           false,
	}
	for _, s := range cat.Servers {
		if _, ok := want[s.Name]; ok {
			want[s.Name] = true
		}
		if len(s.Languages) == 0 || s.Bin == "" {
			t.Errorf("%s: missing languages or bin", s.Name)
		}
	}
	for name, seen := range want {
		if !seen {
			t.Errorf("catalog is missing %s", name)
		}
	}
}

func TestInstallUninstallRoundTrip(t *testing.T) {
	dataDir := testDataDir(t)
	archive := tgz(t, "ty-x86_64-unknown-linux-gnu", map[string]string{"ty": "#!/bin/sh\necho hi\n"})
	srv := &Server{
		Name: "ty", Version: "1.5.0", Bin: "ty",
		Platforms: map[string]Platform{},
	}
	platform := Platform{
		Archive: ArchiveTarGz, Strip: 1,
		URL:    "https://example.test/ty.tar.gz",
		SHA256: hexSum(archive),
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(archive)
	}))
	defer server.Close()
	platform.URL = server.URL

	res, err := Install(t.Context(), srv, platform, Options{DataDir: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	if res.Skipped || res.Replaced {
		t.Fatalf("unexpected result: %+v", res)
	}
	bin := filepath.Join(ServerDir(dataDir, "ty"), "ty")
	info, err := os.Stat(bin)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("mode %o, want executable", info.Mode().Perm())
	}
	stamp, err := ReadStamp(dataDir, "ty")
	if err != nil {
		t.Fatal(err)
	}
	if stamp.Version != "1.5.0" || stamp.Bin != "ty" {
		t.Fatalf("stamp %+v", stamp)
	}
	// Re-installing the same version is a no-op, not a rewrite.
	again, err := Install(t.Context(), srv, platform, Options{DataDir: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	if !again.Skipped {
		t.Fatalf("second install should be skipped: %+v", again)
	}
	// Nothing landed in the tools bin dir: language servers are not tools.
	if _, err := os.Stat(filepath.Join(dataDir, "bin", "ty")); !os.IsNotExist(err) {
		t.Fatal("a language server leaked into the tools bin dir")
	}

	if _, err := Uninstall(Options{DataDir: dataDir}, "ty"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(ServerDir(dataDir, "ty")); !os.IsNotExist(err) {
		t.Fatal("uninstall left the install dir behind")
	}
	if _, err := ReadStamp(dataDir, "ty"); err != ErrNoStamp {
		t.Fatalf("uninstall left a stamp behind: %v", err)
	}
}

func TestInstallRejectsChecksumMismatch(t *testing.T) {
	dataDir := testDataDir(t)
	archive := tgz(t, "p", map[string]string{"ty": "x"})
	srv := &Server{Name: "ty", Version: "1.5.0", Bin: "ty"}
	platform := Platform{Archive: ArchiveTarGz, Strip: 1, URL: "https://example.test/x", SHA256: strings.Repeat("0", 64)}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(archive)
	}))
	defer server.Close()
	platform.URL = server.URL
	_, err := Install(t.Context(), srv, platform, Options{DataDir: dataDir})
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("want a checksum error, got %v", err)
	}
	if _, statErr := os.Lstat(ServerDir(dataDir, "ty")); !os.IsNotExist(statErr) {
		t.Fatal("a failed install left a directory behind")
	}
}

func TestInstallRefusesUnmanagedDirWithoutForce(t *testing.T) {
	dataDir := testDataDir(t)
	if err := os.MkdirAll(ServerDir(dataDir, "ty"), 0o755); err != nil {
		t.Fatal(err)
	}
	archive := tgz(t, "p", map[string]string{"ty": "x"})
	srv := &Server{Name: "ty", Version: "1.5.0", Bin: "ty"}
	platform := Platform{Archive: ArchiveTarGz, Strip: 1, SHA256: hexSum(archive)}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(archive)
	}))
	defer server.Close()
	platform.URL = server.URL
	_, err := Install(t.Context(), srv, platform, Options{DataDir: dataDir})
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("want an already-exists error, got %v", err)
	}
}

func TestExtractGzBare(t *testing.T) {
	dataDir := testDataDir(t)
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	_, err := gz.Write([]byte("#!/bin/sh\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	srv := &Server{Name: "rust-analyzer", Version: "x", Bin: "rust-analyzer"}
	platform := Platform{Archive: ArchiveGz, SHA256: hexSum(buf.Bytes())}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(buf.Bytes())
	}))
	defer server.Close()
	platform.URL = server.URL
	if _, err := Install(t.Context(), srv, platform, Options{DataDir: dataDir}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(ServerDir(dataDir, "rust-analyzer"), "rust-analyzer"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("mode %o, want executable", info.Mode().Perm())
	}
}

func TestMemberNameRejectsEscapes(t *testing.T) {
	for _, name := range []string{"../evil", "/abs/evil", "a/../../evil", ""} {
		if _, ok := memberName(name, 0); ok {
			t.Errorf("memberName(%q) should be rejected", name)
		}
	}
	if n, ok := memberName("package/tsrs", 1); !ok || n != "tsrs" {
		t.Errorf("memberName(package/tsrs, 1) = %q, %v", n, ok)
	}
}

func TestStatusesResolvesStates(t *testing.T) {
	dataDir := testDataDir(t)
	cat := &Catalog{Servers: []Server{{
		Name: "ty", Version: "1.5.0", Bin: "ty", Languages: []string{"python"},
		Platforms: map[string]Platform{
			"linux-amd64": {Archive: ArchiveTarGz, URL: "https://example.test/x", SHA256: strings.Repeat("a", 64)},
		},
	}}}
	list, err := Statuses(cat, "linux", "amd64", dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].State != StateMissing || !list[0].Available {
		t.Fatalf("unexpected statuses: %+v", list)
	}
	// A platform the catalog does not carry is unsupported, not an error.
	list, err = Statuses(cat, "windows", "amd64", dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if list[0].State != StateUnsupported || list[0].Available {
		t.Fatalf("unexpected statuses: %+v", list)
	}
}
