package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"sync"

	"github.com/coder/websocket"

	"suwu/pkg/auth"
	"suwu/pkg/lsp"
)

// The language-server endpoints for the Code Explorer settings. Language
// servers are not tools: they live in their own catalog (lsp/catalog.json)
// and install under <dataDir>/lib/lsp, never onto PATH
// (docs/code_explorer_lsp_support_plan.md §4a).
const (
	lspServersListRoute      = "/api/lsp/servers"
	lspServersInstallRoute   = "/api/lsp/servers/install"
	lspServersUninstallRoute = "/api/lsp/servers/uninstall"
	lspToolpathsRoute        = "/api/lsp/servers/toolpaths"
)

// lspBusy is the single-flight guard for installs, mirroring toolsBusy: one
// server at a time keeps the download budget and the lib-dir lock simple; the
// second click gets a 409 instead of a request parked behind a download.
type lspBusy struct {
	mu    sync.Mutex
	taken bool
}

func (b *lspBusy) acquire() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.taken {
		return false
	}
	b.taken = true
	return true
}

func (b *lspBusy) release() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.taken = false
}

// handleLspServers dispatches /api/lsp/servers and its sub-paths.
func (s *Server) handleLspServers(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case lspServersListRoute:
		s.handleLspServersList(w, r)
	case lspServersInstallRoute:
		s.handleLspServersInstall(w, r)
	case lspServersUninstallRoute:
		s.handleLspServersUninstall(w, r)
	case lspToolpathsRoute:
		s.handleLspToolpaths(w, r)
	default:
		writePlain(w, http.StatusNotFound, "Not Found")
	}
}

// loadLspCatalog returns the catalog embedded in this binary. Unlike the
// tools catalog there is no remote origin to refresh: the pins are part of
// the release, and bumping them is a code change.
func (s *Server) loadLspCatalog() (*lsp.Catalog, error) {
	return lsp.Builtin()
}

// GET /api/lsp/servers -> the catalog resolved against this machine.
func (s *Server) handleLspServersList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writePlain(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	if s.validateRequest(w, r) == "" {
		return
	}
	cat, err := s.loadLspCatalog()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	list, err := lsp.Statuses(cat, runtime.GOOS, runtime.GOARCH, s.dataDir)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"os":      runtime.GOOS,
		"arch":    runtime.GOARCH,
		"libDir":  lsp.LibDir(s.dataDir),
		"servers": list,
	})
}

// GET /api/lsp/servers/toolpaths -> the saved toolchain overrides.
// PUT /api/lsp/servers/toolpaths {toolpaths:{key: path}} -> validate and
// save them. The whole map is replaced on every PUT (last writer wins), so a
// Reset is just the map minus that key. See
// docs/lsp_toolchain_resolution_plan.md §2.
func (s *Server) handleLspToolpaths(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPut {
		w.Header().Set("Allow", "GET, PUT")
		writePlain(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	if s.validateRequest(w, r) == "" {
		return
	}
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, map[string]any{"toolpaths": lsp.LoadToolOverrides(s.dataDir)})
		return
	}
	var req struct {
		Toolpaths map[string]string `json:"toolpaths"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	saved, err := lsp.SaveToolOverrides(s.dataDir, req.Toolpaths)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"toolpaths": saved})
}

// POST /api/lsp/servers/install {name}
func (s *Server) handleLspServersInstall(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writePlain(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	if s.validateRequest(w, r) == "" {
		return
	}
	var req struct {
		Name  string `json:"name"`
		Force bool   `json:"force"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name is required"})
		return
	}
	cat, err := s.loadLspCatalog()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	srv, ok := cat.Find(name)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": fmt.Sprintf("%s is not in the catalog", name)})
		return
	}
	platform, ok := srv.For(runtime.GOOS, runtime.GOARCH)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{
			"error": fmt.Sprintf("%s has no build for %s", name, lsp.PlatformKey(runtime.GOOS, runtime.GOARCH)),
		})
		return
	}

	if !s.lspBusy.acquire() {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "an install is already running"})
		return
	}
	defer s.lspBusy.release()

	res, err := lsp.Install(r.Context(), srv, platform, lsp.Options{
		DataDir: s.dataDir,
		Force:   req.Force,
	})
	if err != nil {
		writeLspError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name":     res.Name,
		"version":  res.Version,
		"dir":      res.Dir,
		"skipped":  res.Skipped,
		"replaced": res.Replaced,
	})
}

// POST /api/lsp/servers/uninstall {name}
func (s *Server) handleLspServersUninstall(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writePlain(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	if s.validateRequest(w, r) == "" {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if !s.lspBusy.acquire() {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "an install is already running"})
		return
	}
	defer s.lspBusy.release()

	res, err := lsp.Uninstall(lsp.Options{DataDir: s.dataDir}, strings.TrimSpace(req.Name))
	if err != nil {
		writeLspError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": res.Name, "version": res.Version})
}

// handleLspWS serves /ws/lsp: the browser's Language Client attaches here and
// the server proxies JSON-RPC to a language server process rooted at the tile's
// workspace. Query: pane (tile id), lang, root (absolute workspace path),
// token.
func (s *Server) handleLspWS(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	d := auth.ValidateWebSocketRequest(s.cfg, r.Host, r.Header.Get("Origin"), q.Get("token"))
	if !d.OK {
		slogWarnWSRejected(r, d)
		writePlain(w, d.Status, d.Reason)
		return
	}
	s.clients.Touch(r.RemoteAddr)

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer func() { conn.CloseNow() }()
	conn.SetReadLimit(lsp.MaxMessageBytes + 1024)

	if err := s.lspMgr.Attach(r.Context(), conn, q.Get("pane"), q.Get("lang"), q.Get("root")); err != nil {
		// Pre-spawn failures (not installed, bad root, too many servers) are
		// announced as a close frame the client can show.
		_ = conn.Write(r.Context(), websocket.MessageText, mustJSON(map[string]any{
			"__suwu": "close",
			"reason": err.Error(),
		}))
		conn.CloseNow()
		return
	}
	// Attach ended the session; the connection is already torn down.
	conn.CloseNow()
}

// writeLspError maps an installer error onto a status code, mirroring
// writeToolsError.
func writeLspError(w http.ResponseWriter, err error) {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "already exists"),
		strings.Contains(msg, "is a symlink"),
		strings.Contains(msg, "not installed by suwu lsp"),
		strings.Contains(msg, "refusing"):
		writeJSON(w, http.StatusConflict, map[string]string{"error": msg})
	case strings.Contains(msg, "checksum mismatch"),
		strings.Contains(msg, "download"):
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": msg})
	case strings.Contains(msg, "no build for"), strings.Contains(msg, "not in the catalog"):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": msg})
	default:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": msg})
	}
}
