package server

// Baikal TODO.md: the per-space task board's read path.
//
// The plan is docs/BAIKAL_TODO_PLAN.md. This file owns:
//
//   - the `hasTodo` decoration on the snapshot (a cheap, cached stat of
//     <space identity cwd>/TODO.md), so the space row can show the icon;
//   - GET /api/baikal/todo, which resolves the space server-side, parses the
//     file with the vendored lutez module, and returns the ticket items with an
//     etag.
//
// Writes live in the same file once phase 3 lands. Nothing here takes a path
// from the client: the request carries a spaceId and the server asks the core
// which directory that space is rooted in.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"suwu/pkg/herdr"
	"suwu/pkg/todomd"
)

const (
	// todoFileName is the fixed name in the space's identity directory. It is
	// deliberately not configurable: the icon and the endpoint are the same
	// contract.
	todoFileName = "TODO.md"
	// todoMaxBytes bounds the file we will read and rewrite. A TODO.md is a
	// list of tickets; this is a sanity ceiling, not a UX limit.
	todoMaxBytes = 64 << 20 // 64 MiB
	// todoStatTTL is how long a hasTodo stat is reused. Snapshot reads arrive
	// per event and per poll, so a burst must not stat every space every time.
	todoStatTTL = 2 * time.Second
)

// todoStatCache remembers whether each space directory has a TODO.md.
type todoStatCache struct {
	mu      sync.Mutex
	entries map[string]todoStatEntry
}

type todoStatEntry struct {
	has bool
	at  time.Time
}

func newTodoStatCache() *todoStatCache {
	return &todoStatCache{entries: map[string]todoStatEntry{}}
}

// hasTodo reports whether dir contains a regular TODO.md, using a short-lived
// cache. A stat error counts as "no": the icon simply does not appear, and the
// drawer would report the real error on open.
func (c *todoStatCache) hasTodo(dir string, now time.Time) bool {
	if dir == "" {
		return false
	}
	key := filepath.Clean(dir)

	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.entries[key]; ok && now.Sub(e.at) < todoStatTTL {
		return e.has
	}
	has := false
	if info, err := os.Lstat(filepath.Join(key, todoFileName)); err == nil && info.Mode().IsRegular() {
		has = true
	}
	// Bound the cache: a session can hold hundreds of forgotten spaces.
	if len(c.entries) > 512 {
		c.entries = map[string]todoStatEntry{}
	}
	c.entries[key] = todoStatEntry{has: has, at: now}
	return has
}

// decorateTodo sets Space.HasTodo on every space of a snapshot. The core never
// knows about TODO.md: it is a fact about the directory, not about herdr.
func (s *Server) decorateTodo(snap *herdr.Snapshot) {
	now := time.Now()
	for i := range snap.Spaces {
		snap.Spaces[i].HasTodo = s.todoStats.hasTodo(snap.Spaces[i].IdentityCwd, now)
	}
}

// todoParser lazily compiles the vendored lutez module. It is created once and
// reused; a compile failure is returned to every caller as a 503 rather than
// being retried on every request.
func (s *Server) todoParser() (*todomd.Parser, error) {
	s.todoParserMu.Lock()
	defer s.todoParserMu.Unlock()
	if s.todoParserErr != nil {
		return nil, s.todoParserErr
	}
	if s.todoParserInst != nil {
		return s.todoParserInst, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p, err := todomd.NewParser(ctx)
	if err != nil {
		s.todoParserErr = fmt.Errorf("todo parser unavailable: %w", err)
		return nil, s.todoParserErr
	}
	s.todoParserInst = p
	return p, nil
}

// CloseTodoParser releases the wasm runtime at shutdown.
func (s *Server) CloseTodoParser() {
	s.todoParserMu.Lock()
	defer s.todoParserMu.Unlock()
	if s.todoParserInst != nil {
		_ = s.todoParserInst.Close()
		s.todoParserInst = nil
	}
	s.todoParserErr = nil
}

// todoFile is a validated, read snapshot of one space's TODO.md.
type todoFile struct {
	Path    string
	Dir     string
	Bytes   []byte
	ETag    string
	ModTime time.Time
	Exists  bool
}

// readTodoFile resolves spaceId in the session's core and reads its TODO.md
// through an os.Root anchored at the space directory, so no path supplied
// anywhere can escape it.
func (s *Server) readTodoFile(r *http.Request, spaceID string) (todoFile, error) {
	dir, err := s.baikalSpaceDir(r, spaceID)
	if err != nil {
		return todoFile{}, err
	}
	if dir == "" {
		return todoFile{}, fmt.Errorf("space %q has no directory", spaceID)
	}
	return readTodoAt(dir)
}

// readTodoAt reads dir/TODO.md through an os.Root anchored at dir. It is split
// from the request path so the file rules — regular file, no symlink, size,
// UTF-8 — can be tested without a running herdr-core.
func readTodoAt(dir string) (todoFile, error) {
	out := todoFile{Dir: dir, Path: filepath.Join(dir, todoFileName)}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return todoFile{}, fmt.Errorf("open space directory: %w", err)
	}
	defer func() { _ = root.Close() }()

	// Lstat, not Stat: a symlink must be rejected outright rather than read
	// through, so the file the board edits is always the real TODO.md.
	info, err := root.Lstat(todoFileName)
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil // exists: false
		}
		return todoFile{}, err
	}
	if info.IsDir() {
		return todoFile{}, fmt.Errorf("%s is a directory", todoFileName)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return todoFile{}, fmt.Errorf("%s is a symlink", todoFileName)
	}
	if !info.Mode().IsRegular() {
		return todoFile{}, fmt.Errorf("%s is not a regular file", todoFileName)
	}
	if info.Size() > todoMaxBytes {
		return todoFile{}, fmt.Errorf("%s is %d bytes, over the %d byte limit",
			todoFileName, info.Size(), todoMaxBytes)
	}

	f, err := root.Open(todoFileName)
	if err != nil {
		return todoFile{}, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, todoMaxBytes+1))
	if err != nil {
		return todoFile{}, err
	}
	if len(data) > todoMaxBytes {
		return todoFile{}, fmt.Errorf("%s is over the %d byte limit", todoFileName, todoMaxBytes)
	}
	if !utf8.Valid(data) {
		return todoFile{}, fmt.Errorf("%s is not valid UTF-8", todoFileName)
	}

	sum := sha256.Sum256(data)
	out.Bytes = data
	out.Exists = true
	out.ETag = "sha256:" + hex.EncodeToString(sum[:])
	out.ModTime = info.ModTime().UTC()
	return out, nil
}

// baikalSpaceDir resolves a space's identity directory from the session's
// core snapshot. The client never sends a path.
func (s *Server) baikalSpaceDir(r *http.Request, spaceID string) (string, error) {
	core := s.baikal.get(baikalSession(r))
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	snap, err := core.Snapshot(ctx)
	if err != nil {
		return "", fmt.Errorf("core snapshot: %w", err)
	}
	for _, space := range snap.Spaces {
		if space.ID == spaceID {
			return space.IdentityCwd, nil
		}
	}
	return "", errSpaceNotFound
}

var errSpaceNotFound = fmt.Errorf("space not found")

// todoResponse is the GET body. Byte spans stay server-side: the client names
// tickets by id, never by offset.
type todoResponse struct {
	Exists  bool          `json:"exists"`
	SpaceID string        `json:"spaceId"`
	Path    string        `json:"path"`
	ETag    string        `json:"etag,omitempty"`
	MTime   string        `json:"mtime,omitempty"`
	Items   []todomd.Item `json:"items"`
}

// handleBaikalTodo answers GET /api/baikal/todo?spaceId=&session=.
func (s *Server) handleBaikalTodo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writePlain(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	if s.validateRequest(w, r) == "" {
		return
	}
	spaceID := r.URL.Query().Get("spaceId")
	if spaceID == "" || !baikalTerminalRE.MatchString(spaceID) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid spaceId"})
		return
	}

	file, err := s.readTodoFile(r, spaceID)
	if err == errSpaceNotFound {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	resp := todoResponse{
		Exists:  file.Exists,
		SpaceID: spaceID,
		Path:    file.Path,
		Items:   []todomd.Item{},
	}
	if !file.Exists {
		writeJSON(w, http.StatusOK, resp)
		return
	}
	resp.ETag = file.ETag
	if !file.ModTime.IsZero() {
		resp.MTime = file.ModTime.Format(time.RFC3339)
	}

	// Cheap revalidation: the drawer polls with If-None-Match while it is open.
	if match := r.Header.Get("If-None-Match"); match != "" && etagsEqual(match, file.ETag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	parser, err := s.todoParser()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": err.Error(),
			"hint":  "rebuild suwu: the vendored lutez module is missing or unusable",
		})
		return
	}
	items, err := parser.Tasks(r.Context(), file.Bytes)
	if err != nil {
		// A parse failure must never look like "no tasks": the UI shows the
		// error and refuses to overwrite a file it could not read.
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{
			"error": "TODO.md could not be parsed: " + err.Error(),
		})
		return
	}
	if items == nil {
		items = []todomd.Item{}
	}
	resp.Items = items

	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("ETag", file.ETag)
	h.Set("Cache-Control", "no-cache")
	_ = json.NewEncoder(w).Encode(resp)
}

// etagsEqual compares two etags, ignoring a weak validator prefix and any
// list, so `W/"sha256:…"` still matches `sha256:…`.
func etagsEqual(a, b string) bool {
	trim := func(s string) string {
		s = strings.TrimSpace(s)
		s = strings.TrimPrefix(s, "W/")
		return strings.Trim(s, `"`)
	}
	for _, part := range strings.Split(a, ",") {
		if trim(part) == trim(b) {
			return true
		}
	}
	return false
}
