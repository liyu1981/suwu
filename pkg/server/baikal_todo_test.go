package server

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"suwu/pkg/herdr"
	"suwu/pkg/todomd"
)

func statusPtr(s todomd.Status) *todomd.Status { return &s }

func strPtr(s string) *string { return &s }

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

// The write cycle in full: read, check the etag, apply, write atomically, and
// answer with the new board. Split from the handler so it runs without a core.
func TestApplyTodoBatch(t *testing.T) {
	newServer := func() *Server {
		return &Server{todoStats: newTodoStatCache(), todoLocks: newTodoWriteLocks()}
	}
	write := func(t *testing.T, dir, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "TODO.md"), []byte(body), 0o640); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("status update", func(t *testing.T) {
		dir := t.TempDir()
		write(t, dir, "# board\n\n- [ ] first\n")
		srv := newServer()

		before, err := readTodoAt(dir)
		if err != nil {
			t.Fatal(err)
		}
		items, status, body := srv.parseTodoFile(before)
		if status != http.StatusOK {
			t.Fatalf("parse status %d: %v", status, body)
		}
		if len(items) != 1 {
			t.Fatalf("got %d items", len(items))
		}

		res := srv.applyTodoBatch(dir, before.ETag, todomd.Ops{
			Updates: []todomd.Update{{ID: items[0].ID, Status: statusPtr(todomd.StatusDoing)}},
		}, false)
		if res.status != http.StatusOK {
			t.Fatalf("status %d: %s", res.status, res.message)
		}
		file, newItems := res.file, res.items
		if file.ETag == before.ETag {
			t.Error("etag did not change after a write")
		}
		if got, _ := os.ReadFile(filepath.Join(dir, "TODO.md")); string(got) != "# board\n\n- [/] first\n" {
			t.Errorf("file = %q", got)
		}
		if len(newItems) != 1 || newItems[0].Status != todomd.StatusDoing {
			t.Errorf("items = %+v", newItems)
		}
		// The file mode survives an atomic replace.
		info, err := os.Stat(filepath.Join(dir, "TODO.md"))
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o640 {
			t.Errorf("mode = %o, want 640", perm)
		}
	})

	t.Run("conflict keeps the file", func(t *testing.T) {
		dir := t.TempDir()
		write(t, dir, "- [ ] first\n")
		srv := newServer()
		before, err := readTodoAt(dir)
		if err != nil {
			t.Fatal(err)
		}
		items, _, _ := srv.parseTodoFile(before)

		// Someone else (an agent in a terminal) edits the file first.
		write(t, dir, "- [ ] first\n- [/] inserted by someone else\n")

		res := srv.applyTodoBatch(dir, before.ETag, todomd.Ops{
			Updates: []todomd.Update{{ID: items[0].ID, Status: statusPtr(todomd.StatusDone)}},
		}, false)
		if res.status != http.StatusConflict {
			t.Fatalf("status %d, want 409 (%s)", res.status, res.message)
		}
		file, current := res.file, res.items
		if len(current) != 2 {
			t.Errorf("conflict should carry the current board, got %+v", current)
		}
		if file.ETag == before.ETag {
			t.Error("conflict etag is stale")
		}
		got, _ := os.ReadFile(filepath.Join(dir, "TODO.md"))
		if !strings.Contains(string(got), "inserted by someone else") {
			t.Errorf("a conflicting batch overwrote the file: %q", got)
		}
		if strings.Contains(string(got), "[x]") {
			t.Errorf("the rejected update was written anyway: %q", got)
		}
	})

	t.Run("missing file", func(t *testing.T) {
		srv := newServer()
		res := srv.applyTodoBatch(t.TempDir(), "sha256:x", todomd.Ops{}, false)
		if res.status != http.StatusNotFound {
			t.Errorf("status %d, want 404", res.status)
		}
	})

	t.Run("bad batch leaves the file untouched", func(t *testing.T) {
		dir := t.TempDir()
		const body = "- [ ] first\n"
		write(t, dir, body)
		srv := newServer()
		before, err := readTodoAt(dir)
		if err != nil {
			t.Fatal(err)
		}
		items, _, _ := srv.parseTodoFile(before)

		res := srv.applyTodoBatch(dir, before.ETag, todomd.Ops{
			Updates: []todomd.Update{{ID: items[0].ID, Text: strPtr("two\nlines")}},
		}, false)
		if res.status != http.StatusBadRequest {
			t.Errorf("status %d (%s), want 400", res.status, res.message)
		}
		got, _ := os.ReadFile(filepath.Join(dir, "TODO.md"))
		if string(got) != body {
			t.Errorf("file changed on a rejected batch: %q", got)
		}
	})

	t.Run("createFile makes an empty board", func(t *testing.T) {
		dir := t.TempDir()
		srv := newServer()
		res := srv.applyTodoBatch(dir, "", todomd.Ops{}, true)
		if res.status != http.StatusOK {
			t.Fatalf("status %d: %s", res.status, res.message)
		}
		if !res.file.Exists {
			t.Fatal("the file was not created")
		}
		got, err := os.ReadFile(filepath.Join(dir, "TODO.md"))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != "# TODO\n" {
			t.Errorf("file = %q, want the heading", got)
		}
		if len(res.items) != 0 {
			t.Errorf("items = %+v, want none", res.items)
		}
		// A second create must not rewrite it.
		again := srv.applyTodoBatch(dir, res.file.ETag, todomd.Ops{}, true)
		if again.status != http.StatusOK {
			t.Fatalf("second create status %d: %s", again.status, again.message)
		}
		after, _ := os.ReadFile(filepath.Join(dir, "TODO.md"))
		if string(after) != string(got) {
			t.Errorf("second create rewrote the file: %q", after)
		}
	})

	t.Run("creating a file that already exists is a no-op", func(t *testing.T) {
		dir := t.TempDir()
		write(t, dir, "- [ ] first\n")
		srv := newServer()
		before, err := readTodoAt(dir)
		if err != nil {
			t.Fatal(err)
		}
		res := srv.applyTodoBatch(dir, before.ETag, todomd.Ops{}, true)
		if res.status != http.StatusOK {
			t.Fatalf("status %d: %s", res.status, res.message)
		}
		got, _ := os.ReadFile(filepath.Join(dir, "TODO.md"))
		if string(got) != "- [ ] first\n" {
			t.Errorf("file = %q, want it untouched", got)
		}
	})

	t.Run("create then read back", func(t *testing.T) {
		dir := t.TempDir()
		write(t, dir, "- [ ] first\n")
		srv := newServer()
		before, err := readTodoAt(dir)
		if err != nil {
			t.Fatal(err)
		}
		res := srv.applyTodoBatch(dir, before.ETag, todomd.Ops{
			Creates: []todomd.Create{{Text: "second", Status: todomd.StatusDone}},
		}, false)
		if res.status != http.StatusOK {
			t.Fatalf("status %d: %s", res.status, res.message)
		}
		file, items := res.file, res.items
		got, _ := os.ReadFile(filepath.Join(dir, "TODO.md"))
		// A create lands at the head of the list, not its tail.
		if string(got) != "- [x] second\n- [ ] first\n" {
			t.Errorf("file = %q", got)
		}
		if len(items) != 2 || items[0].Status != todomd.StatusDone {
			t.Errorf("items = %+v", items)
		}
		if items[0].Ordinal != 1 || items[1].Ordinal != 2 {
			t.Errorf("ordinals = %d,%d, want 1,2", items[0].Ordinal, items[1].Ordinal)
		}
		// The returned etag must match a fresh read, or the next save 409s.
		fresh, err := readTodoAt(dir)
		if err != nil {
			t.Fatal(err)
		}
		if fresh.ETag != file.ETag {
			t.Errorf("etag %q, fresh read %q", file.ETag, fresh.ETag)
		}
	})
}

// writeAtomic must publish the new bytes and leave no temp file behind.
func TestWriteAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "TODO.md")
	if err := os.WriteFile(path, []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeAtomic(path, []byte("new\n"), 0o600); err != nil {
		t.Fatalf("writeAtomic: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new\n" {
		t.Errorf("file = %q", got)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("directory holds %v, want only TODO.md", names)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("mode = %o, want 600", perm)
	}
}

// The write verb sits behind the same auth and validation as the read verb.
func TestBaikalTodoWriteEndpoint(t *testing.T) {
	ts := baikalServer(t)

	t.Run("requires auth", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/baikal/todo",
			strings.NewReader(`{"spaceId":"s1","baseEtag":"x","creates":[{"text":"a"}]}`))
		req.Host = "127.0.0.1"
		req.Header.Set("Content-Type", "application/json")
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
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/baikal/todo?token=testtoken",
			strings.NewReader(`{"spaceId":"../etc","baseEtag":"x","creates":[{"text":"a"}]}`))
		req.Host = "127.0.0.1"
		req.Header.Set("Content-Type", "application/json")
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", resp.StatusCode)
		}
	})

	t.Run("no changes", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/baikal/todo?token=testtoken",
			strings.NewReader(`{"spaceId":"s1","baseEtag":"x"}`))
		req.Host = "127.0.0.1"
		req.Header.Set("Content-Type", "application/json")
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", resp.StatusCode)
		}
	})

	t.Run("invalid body", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/baikal/todo?token=testtoken",
			strings.NewReader(`{`))
		req.Host = "127.0.0.1"
		req.Header.Set("Content-Type", "application/json")
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", resp.StatusCode)
		}
	})

	t.Run("read still answers GET", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/baikal/todo?spaceId=s1&token=testtoken", nil)
		req.Host = "127.0.0.1"
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusMethodNotAllowed {
			t.Fatal("GET was rejected; the dispatcher lost the read verb")
		}
	})

	t.Run("unsupported verb", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/baikal/todo?spaceId=s1&token=testtoken", nil)
		req.Host = "127.0.0.1"
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d, want 405", resp.StatusCode)
		}
		if allow := resp.Header.Get("Allow"); allow != "GET, POST" {
			t.Errorf("Allow = %q", allow)
		}
	})
}
