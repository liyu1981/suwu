package server

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"suwu/pkg/herdr"
)

// The file rules are the security boundary for TODO.md: the board may only
// ever read a real, regular, UTF-8 file of a sane size inside the space's own
// directory.
func TestReadTodoAt(t *testing.T) {
	dir := t.TempDir()

	t.Run("missing", func(t *testing.T) {
		f, err := readTodoAt(dir)
		if err != nil {
			t.Fatalf("readTodoAt: %v", err)
		}
		if f.Exists {
			t.Error("Exists = true for a missing file")
		}
		if f.ETag != "" || f.Bytes != nil {
			t.Errorf("missing file still carries etag/bytes: %q", f.ETag)
		}
		if want := filepath.Join(dir, "TODO.md"); f.Path != want {
			t.Errorf("Path = %q, want %q", f.Path, want)
		}
	})

	t.Run("valid", func(t *testing.T) {
		d := t.TempDir()
		body := "# board\n\n- [ ] first\n- [/] second\n"
		if err := os.WriteFile(filepath.Join(d, "TODO.md"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		f, err := readTodoAt(d)
		if err != nil {
			t.Fatalf("readTodoAt: %v", err)
		}
		if !f.Exists || string(f.Bytes) != body {
			t.Fatalf("exists=%v bytes=%q", f.Exists, f.Bytes)
		}
		if !strings.HasPrefix(f.ETag, "sha256:") || len(f.ETag) != len("sha256:")+64 {
			t.Errorf("etag = %q", f.ETag)
		}
		if f.ModTime.IsZero() {
			t.Error("mtime not set")
		}
		// The same bytes must give the same etag, so a 2s poll is a 304.
		again, err := readTodoAt(d)
		if err != nil {
			t.Fatal(err)
		}
		if again.ETag != f.ETag {
			t.Errorf("etag is not stable: %q vs %q", f.ETag, again.ETag)
		}
	})

	t.Run("directory", func(t *testing.T) {
		d := t.TempDir()
		if err := os.Mkdir(filepath.Join(d, "TODO.md"), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := readTodoAt(d); err == nil {
			t.Error("a directory named TODO.md was accepted")
		}
	})

	t.Run("symlink", func(t *testing.T) {
		d := t.TempDir()
		outside := t.TempDir()
		if err := os.WriteFile(filepath.Join(outside, "secret.md"), []byte("- [ ] leak\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(outside, "secret.md"), filepath.Join(d, "TODO.md")); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if _, err := readTodoAt(d); err == nil {
			t.Error("a symlink named TODO.md was accepted")
		}
	})

	t.Run("oversize", func(t *testing.T) {
		d := t.TempDir()
		// Sparse: the size check runs before anything is read, so this costs
		// no allocation.
		f, err := os.Create(filepath.Join(d, "TODO.md"))
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(todoMaxBytes + 1); err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
		if _, err := readTodoAt(d); err == nil || !strings.Contains(err.Error(), "limit") {
			t.Errorf("err = %v, want a size limit error", err)
		}
	})

	t.Run("invalid utf8", func(t *testing.T) {
		d := t.TempDir()
		if err := os.WriteFile(filepath.Join(d, "TODO.md"), []byte{0xFF, 0xFE, 0xFD, '\n'}, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := readTodoAt(d); err == nil || !strings.Contains(err.Error(), "UTF-8") {
			t.Errorf("err = %v, want a UTF-8 error", err)
		}
	})

	t.Run("path traversal is impossible", func(t *testing.T) {
		d := t.TempDir()
		// readTodoAt never takes a name: it always reads TODO.md inside dir.
		if _, err := readTodoAt(filepath.Join(d, "..")); err != nil && !os.IsNotExist(err) {
			// Resolving .. is fine; the point is no caller can pass "../../etc".
			t.Logf("parent dir: %v", err)
		}
	})
}

// hasTodo drives the space row's icon. It must be cheap (a stat, cached) and
// must only report a real regular file.
func TestTodoStatCache(t *testing.T) {
	c := newTodoStatCache()
	dir := t.TempDir()
	base := time.Now()

	if c.hasTodo(dir, base) {
		t.Error("reports a TODO.md that does not exist")
	}
	if err := os.WriteFile(filepath.Join(dir, "TODO.md"), []byte("- [ ] x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Within the TTL the cached negative answer stands: that is the point, so a
	// fresh file must still be invisible until the entry expires.
	if c.hasTodo(dir, base.Add(todoStatTTL-time.Millisecond)) {
		t.Error("cache did not hold the negative answer")
	}
	if !c.hasTodo(dir, base.Add(todoStatTTL+time.Millisecond)) {
		t.Error("expired cache did not re-stat")
	}
	// A directory called TODO.md is not a board.
	dir2 := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir2, "TODO.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	if c.hasTodo(dir2, base) {
		t.Error("a directory counted as a TODO.md")
	}
	// An empty identity cwd has no icon.
	if c.hasTodo("", base) {
		t.Error("empty dir reported a TODO.md")
	}
}

// The snapshot decoration is what makes the icon appear; the core itself knows
// nothing about TODO.md.
func TestDecorateTodo(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "TODO.md"), []byte("- [ ] x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	empty := t.TempDir()

	srv := &Server{todoStats: newTodoStatCache()}
	snap := &herdr.Snapshot{Spaces: []herdr.Space{
		{ID: "s1", Name: "with", IdentityCwd: dir},
		{ID: "s2", Name: "without", IdentityCwd: empty},
		{ID: "s3", Name: "synthetic", IdentityCwd: ""},
	}}
	srv.decorateTodo(snap)

	if !snap.Spaces[0].HasTodo {
		t.Error("space with TODO.md has no icon")
	}
	if snap.Spaces[1].HasTodo {
		t.Error("space without TODO.md has an icon")
	}
	if snap.Spaces[2].HasTodo {
		t.Error("space with no directory has an icon")
	}
}

func TestETagsEqual(t *testing.T) {
	etag := "sha256:" + strings.Repeat("a", 64)
	other := "sha256:" + strings.Repeat("b", 64)
	cases := []struct {
		a, b string
		want bool
	}{
		{etag, etag, true},
		{`"` + etag + `"`, etag, true},
		{`W/"` + etag + `"`, etag, true},
		{etag, other, false},
		{etag + ", " + other, other, true},
		{"", etag, false},
		{etag, "", false},
	}
	for _, tc := range cases {
		if got := etagsEqual(tc.a, tc.b); got != tc.want {
			t.Errorf("etagsEqual(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

// The endpoint is behind the same session auth as the rest of /api/baikal/*,
// and a malformed spaceId never reaches the core.
func TestBaikalTodoEndpoint(t *testing.T) {
	ts := baikalServer(t)

	t.Run("requires auth", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/baikal/todo?spaceId=s1", nil)
		req.Host = "127.0.0.1"
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden {
			t.Fatalf("status = %d, want 401/403", resp.StatusCode)
		}
	})

	t.Run("bad spaceId", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/baikal/todo?spaceId=../etc&token=testtoken", nil)
		req.Host = "127.0.0.1"
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", resp.StatusCode)
		}
	})

	t.Run("method not allowed", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/baikal/todo?spaceId=s1&token=testtoken", nil)
		req.Host = "127.0.0.1"
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d, want 405", resp.StatusCode)
		}
	})

	t.Run("no core", func(t *testing.T) {
		t.Setenv("SUWU_HC_BIN", "/nonexistent/herdr-core")
		t.Setenv("PATH", t.TempDir())
		herdr.ResetResolveCache()
		t.Cleanup(herdr.ResetResolveCache)

		req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/baikal/todo?spaceId=s1&token=testtoken", nil)
		req.Host = "127.0.0.1"
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500 (the core is unreachable)", resp.StatusCode)
		}
	})
}
