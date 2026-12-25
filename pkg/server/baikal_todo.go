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
	"errors"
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
	// todoSeed is what a newly created TODO.md starts with.
	todoSeed = "# TODO\n"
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

// handleBaikalTodo dispatches the board's two verbs: GET reads, POST writes.
// Both take the per-space lock so a save can never race a poll's read.
func (s *Server) handleBaikalTodo(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleBaikalTodoRead(w, r)
	case http.MethodPost:
		s.handleBaikalTodoWrite(w, r)
	default:
		w.Header().Set("Allow", "GET, POST")
		writePlain(w, http.StatusMethodNotAllowed, "Method Not Allowed")
	}
}

// todoSpaceID validates the one identifier the client is allowed to send.
func todoSpaceID(r *http.Request) (string, bool) {
	spaceID := r.URL.Query().Get("spaceId")
	if spaceID == "" || !baikalTerminalRE.MatchString(spaceID) {
		return "", false
	}
	return spaceID, true
}

// handleBaikalTodoRead answers GET /api/baikal/todo?spaceId=&session=.
func (s *Server) handleBaikalTodoRead(w http.ResponseWriter, r *http.Request) {
	if s.validateRequest(w, r) == "" {
		return
	}
	spaceID, ok := todoSpaceID(r)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid spaceId"})
		return
	}

	unlock := s.todoLocks.lock(spaceID)
	defer unlock()

	file, err := s.readTodoFile(r, spaceID)
	if errors.Is(err, errSpaceNotFound) {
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

	items, status, body := s.parseTodoFile(file)
	if status != http.StatusOK {
		writeJSON(w, status, body)
		return
	}
	resp.Items = items

	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("ETag", file.ETag)
	h.Set("Cache-Control", "no-cache")
	_ = json.NewEncoder(w).Encode(resp)
}

// parseTodoFile runs the vendored parser over a read file. A parse failure is
// an error the UI must show: an empty board would invite a save that destroys a
// file this build could not read.
func (s *Server) parseTodoFile(file todoFile) ([]todomd.Item, int, map[string]string) {
	parser, err := s.todoParser()
	if err != nil {
		return nil, http.StatusServiceUnavailable, map[string]string{
			"error": err.Error(),
			"hint":  "rebuild suwu: the vendored lutez module is missing or unusable",
		}
	}
	items, err := parser.Tasks(context.Background(), file.Bytes)
	if err != nil {
		return nil, http.StatusUnprocessableEntity, map[string]string{
			"error": "TODO.md could not be parsed: " + err.Error(),
		}
	}
	if items == nil {
		items = []todomd.Item{}
	}
	return items, http.StatusOK, nil
}

type todoWriteRequest struct {
	SpaceID  string          `json:"spaceId"`
	BaseETag string          `json:"baseEtag"`
	Updates  []todomd.Update `json:"updates"`
	Creates  []todomd.Create `json:"creates"`
	Deletes  []string        `json:"deletes"`
	// CreateFile makes an empty TODO.md when the space has none, which is how
	// the space menu offers "Create TODO.md" without a second endpoint.
	CreateFile bool `json:"createFile,omitempty"`
}

// handleBaikalTodoWrite answers POST /api/baikal/todo: apply a debounced batch
// of ticket changes, but only if the file is still the one the client read.
func (s *Server) handleBaikalTodoWrite(w http.ResponseWriter, r *http.Request) {
	if s.validateRequest(w, r) == "" {
		return
	}
	var req todoWriteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	if req.SpaceID == "" || !baikalTerminalRE.MatchString(req.SpaceID) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid spaceId"})
		return
	}
	ops := todomd.Ops{Updates: req.Updates, Creates: req.Creates, Deletes: req.Deletes}
	if ops.Empty() && !req.CreateFile {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "no changes"})
		return
	}

	dir, err := s.baikalSpaceDir(r, req.SpaceID)
	if errors.Is(err, errSpaceNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if dir == "" {
		writeJSON(w, http.StatusNotFound, map[string]string{
			"error": "space has no directory",
		})
		return
	}

	unlock := s.todoLocks.lock(req.SpaceID)
	defer unlock()

	res := s.applyTodoBatch(dir, req.BaseETag, ops, req.CreateFile)
	if res.status != http.StatusOK {
		if res.status == http.StatusConflict {
			// Hand back the current board so the UI can show what changed
			// instead of only saying that something did.
			writeJSON(w, res.status, map[string]any{
				"error":    res.message,
				"conflict": true,
				"etag":     res.file.ETag,
				"items":    res.items,
				"path":     res.file.Path,
			})
			return
		}
		writeJSON(w, res.status, map[string]string{"error": res.message})
		return
	}
	body := map[string]any{
		"exists":  true,
		"spaceId": req.SpaceID,
		"path":    res.file.Path,
		"etag":    res.file.ETag,
		"items":   res.items,
	}
	// The ids this batch's tickets now carry, so a client that kept typing
	// during the save can re-key what is still pending.
	if len(res.remap) > 0 {
		body["remap"] = res.remap
	}
	writeJSON(w, http.StatusOK, body)
}

// applyTodoBatch is the whole read-check-write cycle for one directory, split
// out of the handler so it can be tested without a running herdr-core.
//
// It returns the file as it now is on disk, its items, the HTTP status to
// answer with, and a message for the non-200 cases ("" when everything went
// well). A conflict returns the file and items it found, which is exactly what
// the client needs to reload.
func (s *Server) applyTodoBatch(dir, baseETag string, ops todomd.Ops, createFile bool) todoWriteResult {
	file, err := readTodoAt(dir)
	if err != nil {
		return todoWriteResult{
			file: todoFile{Dir: dir}, status: http.StatusInternalServerError, message: err.Error(),
		}
	}
	items := []todomd.Item{}
	if file.Exists {
		parsed, status, body := s.parseTodoFile(file)
		if status != http.StatusOK {
			return todoWriteResult{file: file, status: status, message: body["error"]}
		}
		items = parsed
		// "Create TODO.md" is an ensure, not an edit: when the file is already
		// there (the stat cache can be up to 2s behind) there is nothing to
		// write and nothing to disagree about.
		if createFile && ops.Empty() {
			return todoWriteResult{file: file, items: items, status: http.StatusOK}
		}
		// Optimistic concurrency: the batch was built against a version of the
		// file that is gone. Merging here would be guessing at another editor's
		// intent. Creating a file has no previous version to disagree with.
		if !etagsEqual(baseETag, file.ETag) {
			return todoWriteResult{
				file: file, items: items, status: http.StatusConflict,
				message: "TODO.md changed on disk",
			}
		}
	} else if len(ops.Creates) == 0 && !createFile {
		return todoWriteResult{
			file: file, status: http.StatusNotFound, message: "TODO.md does not exist in this space",
		}
	}
	if !file.Exists && createFile {
		// A heading makes the new file recognisable in an editor and gives the
		// board an obvious place to add its first ticket.
		file.Bytes = []byte(todoSeed)
	}

	updated, err := todomd.Apply(file.Bytes, items, ops)
	if err != nil {
		return todoWriteResult{
			file: file, items: items, status: http.StatusBadRequest, message: err.Error(),
		}
	}
	// Defensive: never write a document this build cannot read back.
	parser, err := s.todoParser()
	if err != nil {
		return todoWriteResult{
			file: file, items: items, status: http.StatusServiceUnavailable, message: err.Error(),
		}
	}
	if _, err := parser.Tasks(context.Background(), updated); err != nil {
		return todoWriteResult{
			file: file, items: items, status: http.StatusUnprocessableEntity,
			message: "refusing to write TODO.md: " + err.Error(),
		}
	}

	mode := os.FileMode(0o644)
	if info, statErr := os.Stat(file.Path); statErr == nil {
		mode = info.Mode().Perm()
	}
	if err := writeAtomic(file.Path, updated, mode); err != nil {
		return todoWriteResult{
			file: file, items: items, status: http.StatusInternalServerError, message: err.Error(),
		}
	}

	written, err := readTodoAt(dir)
	if err != nil {
		return todoWriteResult{
			file: file, items: items, status: http.StatusInternalServerError, message: err.Error(),
		}
	}
	newItems, status, body := s.parseTodoFile(written)
	if status != http.StatusOK {
		return todoWriteResult{
			file: written, status: status, message: body["error"],
		}
	}
	return todoWriteResult{
		file:   written,
		items:  newItems,
		remap:  todomd.RemapIDs(items, newItems, ops.Deletes),
		status: http.StatusOK,
	}
}

// todoWriteResult is one write cycle's answer: the file as it now is, the
// board it holds, the id remap the client needs to keep typing, and the HTTP
// status/message for everything that went wrong.
type todoWriteResult struct {
	file    todoFile
	items   []todomd.Item
	remap   map[string]string
	status  int
	message string
}

// writeAtomic replaces path with data, preserving the file's mode. A crash
// leaves the old file: the temp file is written and synced first, and only a
// successful rename publishes it.
func writeAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpName := tmp.Name()
	defer func() {
		// A successful rename makes this a no-op; on any failure it is what
		// keeps the directory clean.
		_ = os.Remove(tmpName)
	}()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("replace %s: %w", filepath.Base(path), err)
	}
	return nil
}

// todoWriteLocks serialises read-parse-write per space, so two saves (or a save
// and a poll) cannot interleave on the same file. Different spaces run in
// parallel; they are different files.
type todoWriteLocks struct {
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

func newTodoWriteLocks() *todoWriteLocks {
	return &todoWriteLocks{locks: map[string]*sync.Mutex{}}
}

// lock returns the unlock function for the space's mutex.
func (l *todoWriteLocks) lock(spaceID string) func() {
	l.mu.Lock()
	if l.locks == nil {
		l.locks = map[string]*sync.Mutex{}
	}
	mu, ok := l.locks[spaceID]
	if !ok {
		mu = &sync.Mutex{}
		l.locks[spaceID] = mu
	}
	l.mu.Unlock()
	mu.Lock()
	return mu.Unlock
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
