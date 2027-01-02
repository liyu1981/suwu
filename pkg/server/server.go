// Package server implements the HTTP routes, static asset serving, and the
// WebSocket PTY bridge for the ghostty-web demo server.
package server

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"suwu/pkg/auth"
	"suwu/pkg/backup"
	"suwu/pkg/db"
	"suwu/pkg/dropbox"
	"suwu/pkg/forward"
	"suwu/pkg/lives2d"
	"suwu/pkg/lsp"
	"suwu/pkg/notify"
	"suwu/pkg/session"
	"suwu/pkg/sftp"
	"suwu/pkg/staticserve"
	"suwu/pkg/todomd"
	"suwu/pkg/winname"
)

// CSP is the Content-Security-Policy applied to all HTML responses.
//   - No inline scripts, no eval, no remote scripts
//   - WebSocket connections allowed to same origin
//   - `blob:` media is allowed so the video background can grab preview frames
//     from OPFS clips with a <video> element
//   - `img-src` allows Gravatar so the login dialog can show the user-configured
//     avatar; the built-in avatars (embedded from frontend/public/avatars) and
//     the local logo are same-origin, so anything unset or failed to load
//     degrades to a built-in avatar. It also allows the image origins declared
//     by the live-wallpaper providers (2D Lives) so search thumbnails render.
//   - Frame ancestors blocked (no framing by other pages)
//
// Image origins come from the registered providers, so a new provider only
// needs to implement ImageOrigins — no edit here.
func cspPolicy() string {
	imgSrc := "img-src 'self' data: blob: https://*.gravatar.com"
	for _, origin := range lives2d.ImageOrigins() {
		imgSrc += " " + origin
	}
	return "default-src 'self'; " +
		"script-src 'self'; " +
		"style-src 'self' 'unsafe-inline'; " +
		"connect-src 'self' ws: wss: blob:; " +
		imgSrc + "; " +
		"media-src 'self' blob:; " +
		"font-src 'self'; " +
		"object-src 'none'; " +
		"frame-ancestors 'self'; " +
		"base-uri 'self'; " +
		"form-action 'self'; " +
		"frame-src 'self'"
}

var mimeTypes = map[string]string{
	".html": "text/html",
	".js":   "application/javascript",
	".mjs":  "application/javascript",
	".css":  "text/css",
	".json": "application/json",
	// A PWA manifest needs its own type (Chrome ignores a sniffed text/plain).
	".webmanifest": "application/manifest+json",
	".wasm":        "application/wasm",
	".png":         "image/png",
	".webp":        "image/webp",
	".svg":         "image/svg+xml",
	".ico":         "image/x-icon",
}

// Server is the demo HTTP + WebSocket server.
type Server struct {
	cfg        *auth.Config
	assets     fs.FS
	sessions   *session.Manager
	notify     *notify.Listener
	forwards   *forward.Manager
	dbSessions *db.Manager
	sftpMgr    *sftp.Manager
	dataDir    string
	startedAt  time.Time
	rateLimit  *RateLimiter
	restLimit  *RateLimiter
	livesLimit *RateLimiter
	// tokenLimit budgets /api/token, the one endpoint that accepts a password,
	// per client address rather than per session (there is no session yet).
	tokenLimit *RateLimiter
	statics    *staticserve.Manager
	clients    *clientGate
	// backupLimit budgets encrypted backup uploads, which the periodic
	// autosave makes on a timer; backups and backupLimit are nil when the
	// data directory is unusable.
	backups     *backup.Store
	backupLimit *RateLimiter
	// extRunner renders extensions; nil means run `suwu gq` in a child process.
	// Tests inject a stub.
	extRunner extensionRunner
	// gzipCache holds compressed copies of static text assets, keyed by
	// handler family + name + size + mtime. See compress.go.
	gzipCache *gzipCache
	// extLegacyWarned makes the one-time "move your extensions dir" warning
	// fire at most once per server.
	extLegacyWarned bool
	// baikal is the herdr-core client registry (one connection per core session).
	baikal *baikalCores
	// todoStats caches the hasTodo stat behind the space list's todo icon.
	todoStats *todoStatCache
	// todoLocks serialises TODO.md read-parse-write per space.
	todoLocks *todoWriteLocks
	// baikalTabs holds the Baikal strip's pills, shared between browsers.
	baikalTabs *baikalTabsStore
	// todoParserMu guards the lazily compiled lutez parser and its first-error.
	todoParserMu   sync.Mutex
	todoParserInst *todomd.Parser
	todoParserErr  error
	// toolsBusy makes the tools page install one tool at a time.
	toolsBusy toolsBusy
	// lspBusy makes the Code Explorer's language-server page install one
	// server at a time.
	lspBusy lspBusy
	// lspMgr owns the language server processes the Code Explorer attaches to.
	lspMgr *lsp.Manager
	// caCertDER is the local CA certificate (DER) served at /ca.crt so a phone
	// can install it and stop warning about the self-signed certificate. Nil
	// when this server does not run HTTPS behind Suwu's own CA.
	caCertDER []byte
}

// SetCACertificate publishes the local CA certificate (PEM) at /ca.crt.
//
// A device can only stop warning about a self-signed certificate by trusting the
// CA that signed it, and running openssl on a phone is not an option, so the
// certificate — never the key — is served. Passing nil (or a non-PEM value) means
// "no local CA": the endpoint 404s instead of handing out a certificate that does
// not match the leaf the browser is looking at.
func (s *Server) SetCACertificate(caPEM []byte) {
	block, _ := pem.Decode(caPEM)
	if block == nil || block.Type != "CERTIFICATE" {
		s.caCertDER = nil
		return
	}
	s.caCertDER = block.Bytes
}

// New creates a Server serving static assets from assetsFS (the web tree)
// and managing keyed PTY sessions through mgr.
func New(cfg *auth.Config, assetsFS fs.FS, sessions *session.Manager, nl *notify.Listener, fwds *forward.Manager, dataDir string) *Server {
	// A Config built by hand (tests, embedders) may predate sessions; the
	// registry is the server's own state either way.
	if cfg != nil && cfg.Sessions == nil {
		cfg.Sessions = auth.NewRegistry()
	}
	// Sessions outlive a restart: without this, every `suwu upgrade` signs every
	// device out, which is half of what the session model is for.
	restoreSessions(cfg, dataDir)
	dbMgr := db.NewManager()
	var backups *backup.Store
	// An empty data dir means "not configured" (tests, embedded use); backups
	// are then simply unavailable rather than written into the process's
	// working directory.
	if dataDir != "" {
		store, err := backup.New(dataDir)
		if err != nil {
			// Backups are additive: an unusable data dir must not stop the
			// server from serving the shell. The endpoints report it and the
			// rest is unaffected.
			slog.Error("backup store unavailable", "error", err)
		} else {
			backups = store
		}
	}
	return &Server{
		cfg:         cfg,
		baikal:      newBaikalCores(),
		lspMgr:      lsp.NewManager(dataDir),
		todoStats:   newTodoStatCache(),
		baikalTabs:  newBaikalTabsStore(dataDir),
		todoLocks:   newTodoWriteLocks(),
		assets:      assetsFS,
		sessions:    sessions,
		notify:      nl,
		forwards:    fwds,
		dbSessions:  dbMgr,
		sftpMgr:     sftp.NewManager(),
		dataDir:     dataDir,
		startedAt:   time.Now(),
		rateLimit:   NewRateLimiter(),
		restLimit:   newRateLimiter(restRateLimitMax),
		livesLimit:  newRateLimiter(livesRateLimitMax),
		tokenLimit:  newRateLimiter(tokenRateLimitMax),
		statics:     staticserve.NewManager(),
		clients:     newClientGate(12 * time.Hour),
		backups:     backups,
		backupLimit: newRateLimiter(backupWriteRateLimitMax),
		gzipCache:   newGzipCache(),
	}
}

// StartDBCleanup starts the background cleanup loop for idle database sessions.
func (s *Server) StartDBCleanup() {
	s.dbSessions.StartCleanupLoop(context.Background())
}

// StartSFTPCleanup starts the background cleanup loop for idle SFTP sessions.
func (s *Server) StartSFTPCleanup() {
	s.sftpMgr.StartCleanupLoop(context.Background())
}

// CloseDBCloses closes all active database sessions.
// CloseDB closes all database sessions.
func (s *Server) CloseDB() {
	s.dbSessions.CloseAll()
}

// CloseSFTP closes every SFTP session and stops the idle-cleanup loop.
func (s *Server) CloseSFTP() {
	if s.sftpMgr != nil {
		s.sftpMgr.Close()
	}
}

// CloseStatic closes every static-serve directory handle.
func (s *Server) CloseStatic() {
	if s.statics != nil {
		s.statics.CloseAll()
	}
}

// StaticServe exposes the in-memory registry so the CLI notify handlers can
// create and manage entries in the same process as the HTTP server.
func (s *Server) StaticServe() *staticserve.Manager { return s.statics }

func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(s.route)
}

func (s *Server) route(w http.ResponseWriter, r *http.Request) {
	slog.Debug("request", "method", r.Method, "path", r.URL.Path, "remote", r.RemoteAddr)

	// A sandboxed preview may request root-absolute URLs such as
	// "/static/app.js". Serve 404 instead of leaking Suwu's own assets.
	if !isStaticPreviewPath(r.URL.Path) && isStaticPreviewRequest(r) {
		http.NotFound(w, r)
		return
	}

	if r.URL.Path == "/staticserve" {
		http.Redirect(w, r, "/", http.StatusMovedPermanently)
		return
	}
	if strings.HasPrefix(r.URL.Path, staticserve.RoutePrefix) {
		s.handleStaticServe(w, r)
		return
	}

	if strings.HasPrefix(r.URL.Path, staticServeAPIPrefix) {
		s.handleStaticServeAPI(w, r)
		return
	}

	if r.URL.Path == "/ws" {
		s.handleWS(w, r)
		return
	}

	if r.URL.Path == "/ws/notify" {
		s.handleNotifyWS(w, r)
		return
	}

	if r.URL.Path == "/ws/xdisplay" {
		s.handleXDisplayWS(w, r)
		return
	}

	if r.URL.Path == "/api/token" {
		s.handleToken(w, r)
		return
	}

	// Login sessions (docs/AUTH_SESSIONS_PLAN.md). Every one of these needs a
	// live session, so they authenticate first and then act on the registry.
	if r.URL.Path == "/api/token/rotate" {
		if current := s.validateRequest(w, r); current != "" {
			s.handleTokenRotate(w, r, current)
		}
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/sessions") {
		if current := s.validateRequest(w, r); current != "" {
			s.handleSessions(w, r, current)
		}
		return
	}

	// Baikal (herdr-core tile): the only client of the core's local socket.
	if strings.HasPrefix(r.URL.Path, "/api/baikal/") {
		s.handleBaikalAPI(w, r)
		return
	}
	if r.URL.Path == "/ws/baikal/attach" {
		s.handleBaikalAttach(w, r)
		return
	}
	if r.URL.Path == "/ws/lsp" {
		s.handleLspWS(w, r)
		return
	}

	if r.URL.Path == "/api/file" {
		s.handleFile(w, r)
		return
	}

	if r.URL.Path == "/api/files/search" {
		s.handleFileSearch(w, r)
		return
	}

	if r.URL.Path == "/api/files/extensions" {
		s.handleFileExtensions(w, r)
		return
	}

	if r.URL.Path == "/api/files" {
		s.handleFiles(w, r)
		return
	}

	if r.URL.Path == "/api/home" {
		s.handleHome(w, r)
		return
	}

	if r.URL.Path == "/api/sync/manifest" {
		s.handleSyncManifest(w, r)
		return
	}

	if r.URL.Path == "/api/file/rename" {
		s.handleFileRename(w, r)
		return
	}

	if r.URL.Path == "/api/file/delete" {
		s.handleFileDelete(w, r)
		return
	}

	if r.URL.Path == "/api/file/chmod" {
		s.handleFileChmod(w, r)
		return
	}

	if r.URL.Path == "/api/file/mkdir" {
		s.handleFileMkdir(w, r)
		return
	}

	if r.URL.Path == "/api/file/chown" {
		s.handleFileChown(w, r)
		return
	}

	if r.URL.Path == "/api/file/upload" {
		s.handleFileUpload(w, r)
		return
	}

	if r.URL.Path == "/api/file/write" {
		s.handleFileWrite(w, r)
		return
	}

	if r.URL.Path == "/api/dropbox/list" {
		s.handleDropboxList(w, r)
		return
	}
	if r.URL.Path == "/api/dropbox/upload" {
		s.handleDropboxUpload(w, r)
		return
	}
	if r.URL.Path == "/api/dropbox/delete" {
		s.handleDropboxDelete(w, r)
		return
	}
	if r.URL.Path == "/api/dropbox/space" {
		s.handleDropboxSpace(w, r)
		return
	}
	if r.URL.Path == "/api/dropbox/cleanup" {
		s.handleDropboxCleanup(w, r)
		return
	}

	if r.URL.Path == "/api/git/commits" {
		s.handleGitCommits(w, r)
		return
	}

	if r.URL.Path == "/api/git/commit" {
		s.handleGitCommitDetails(w, r)
		return
	}

	if r.URL.Path == "/api/file/diff" {
		s.handleFileDiff(w, r)
		return
	}

	if r.URL.Path == "/api/git/compare" || r.URL.Path == "/api/git/compare/file" {
		s.handleGitCompare(w, r)
		return
	}

	if r.URL.Path == "/api/git/diff" {
		s.handleGitDiff(w, r)
		return
	}

	if r.URL.Path == "/api/git/action" {
		s.handleGitAction(w, r)
		return
	}

	if r.URL.Path == "/api/git/branches" {
		s.handleGitBranches(w, r)
		return
	}

	if r.URL.Path == "/api/git/push-info" {
		s.handleGitPushInfo(w, r)
		return
	}

	if r.URL.Path == "/api/git/worktrees" {
		s.handleGitWorktrees(w, r)
		return
	}

	if r.URL.Path == "/api/forward/start" {
		s.handleForwardStart(w, r)
		return
	}

	if r.URL.Path == "/api/forward/stop" {
		s.handleForwardStop(w, r)
		return
	}

	if r.URL.Path == "/api/forward/remove" {
		s.handleForwardRemove(w, r)
		return
	}

	if r.URL.Path == "/api/forward/status" || strings.HasPrefix(r.URL.Path, "/api/forward/status/") {
		s.handleForwardStatus(w, r)
		return
	}

	if r.URL.Path == "/api/forward/server-ports" {
		s.handleForwardServerPorts(w, r)
		return
	}

	if strings.HasPrefix(r.URL.Path, "/api/db/") {
		s.handleDBBrowser(w, r)
		return
	}

	if strings.HasPrefix(r.URL.Path, "/api/rest/") {
		s.handleRESTHelper(w, r)
		return
	}

	if strings.HasPrefix(r.URL.Path, sftpRoutePrefix) {
		s.handleSftp(w, r)
		return
	}

	if strings.HasPrefix(r.URL.Path, lives2dRoutePrefix) {
		s.handleLives2D(w, r)
		return
	}

	if r.URL.Path == "/api/server-info" {
		s.handleServerInfo(w, r)
		return
	}

	if r.URL.Path == "/api/backup" {
		s.handleBackup(w, r)
		return
	}

	if r.URL.Path == "/api/backup/meta" {
		s.handleBackupMeta(w, r)
		return
	}

	if r.URL.Path == "/api/backup/blob" {
		s.handleBackupBlob(w, r)
		return
	}

	if r.URL.Path == "/api/update/check" {
		s.handleUpdateCheck(w, r)
		return
	}

	if r.URL.Path == "/api/update/upgrade" {
		s.handleUpdateUpgrade(w, r)
		return
	}

	if r.URL.Path == "/api/extensions" {
		s.handleExtensionsList(w, r)
		return
	}

	if r.URL.Path == "/api/backgrounds" {
		s.handleBackgroundsList(w, r)
		return
	}

	if strings.HasPrefix(r.URL.Path, "/api/tools") {
		s.handleTools(w, r)
		return
	}

	if strings.HasPrefix(r.URL.Path, "/api/lsp/servers") {
		s.handleLspServers(w, r)
		return
	}

	// Server-scoped extension records (docs/EXTENSION_TILE_PLAN.md §4.8).
	if strings.HasPrefix(r.URL.Path, extDataPrefix) {
		s.handleExtData(w, r)
		return
	}

	if strings.HasPrefix(r.URL.Path, extensionAPIRoutePrefix) {
		s.handleExtensionAPI(w, r)
		return
	}

	if strings.HasPrefix(r.URL.Path, extensionStaticRoutePrefix) {
		s.handleExtensionStatic(w, r)
		return
	}

	if strings.HasPrefix(r.URL.Path, backgroundRoutePrefix) {
		s.handleBackgroundStatic(w, r)
		return
	}

	if strings.HasPrefix(r.URL.Path, extensionRoutePrefix) {
		s.handleExtension(w, r)
		return
	}

	// The local CA certificate, for installing trust on a phone. Public on
	// purpose: a device has to be able to fetch it before it trusts anything this
	// server says (the same reason the manifest and icons are public).
	if r.URL.Path == caCertRoute {
		s.handleCACert(w, r)
		return
	}

	if r.URL.Path == "/" || r.URL.Path == "/index.html" {
		s.serveAsset(w, r, "index.html")
		return
	}

	// Static assets produced by the Vite build live under /assets/.
	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if name != "" && fileExists(s.assets, name) {
		s.serveAsset(w, r, name)
		return
	}

	if path.Ext(r.URL.Path) == "" {
		// Client-side route handled by the TanStack Router app.
		s.serveAsset(w, r, "index.html")
		return
	}

	http.NotFound(w, r)
}

func fileExists(fsys fs.FS, name string) bool {
	f, err := fsys.Open(name)
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	return err == nil && !info.IsDir()
}

// caCertRoute is where the local CA certificate is published. .crt is what iOS
// and Android offer to install as a profile; the DER body is the format both
// accept.
const caCertRoute = "/ca.crt"

func (s *Server) handleCACert(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if len(s.caCertDER) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/x-x509-ca-cert")
	w.Header().Set("Content-Disposition", `attachment; filename="suwu-local-ca.crt"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Length", strconv.Itoa(len(s.caCertDER)))
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(s.caCertDER)
}

func (s *Server) serveAsset(w http.ResponseWriter, r *http.Request, name string) {
	name = path.Clean("/" + name)
	file, err := s.assets.Open(strings.TrimPrefix(name, "/"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()

	info, statErr := file.Stat()
	if statErr == nil && info.IsDir() {
		http.NotFound(w, r)
		return
	}

	if ctype, ok := mimeTypes[path.Ext(name)]; ok {
		w.Header().Set("Content-Type", ctype)
	}
	// Security headers (CSP set only on HTML documents to avoid blocking WebSocket upgrades)
	if path.Ext(name) == ".html" {
		w.Header().Set("Content-Security-Policy", cspPolicy())
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")

	// Embedded assets are immutable for the life of the process, so the name is
	// a stable cache key (no size/mtime needed).
	key := "app:" + name

	// Cache first: a compressed body that is already known can be served without
	// reading the file at all. A page load pulls several megabytes of assets and
	// the browser cannot cache them (Cache-Control: no-store above), so reading
	// them on every reload made this the largest source of garbage in a
	// long-running server (docs/MEMORY_GROWTH_INVESTIGATION.md §5.8).
	if statErr == nil && gzipEligible(r, name, info.Size()) {
		if body, ok := s.gzipCache.get(key); ok {
			serveCachedGzip(w, r, body)
			return
		}
	}

	data, err := io.ReadAll(file)
	if err != nil {
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	s.writeStaticBody(w, r, key, name, data)
}

// RateLimiter tracks request counts per token for rate limiting.
type RateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*tokenBucket
	max     int
}

type tokenBucket struct {
	count   int
	resetAt time.Time
}

const rateLimitWindow = time.Minute
const rateLimitMax = 60       // max requests per window for destructive ops
const restRateLimitMax = 240  // max outbound REST helper requests per window
const livesRateLimitMax = 120 // max outbound live-wallpaper requests per window

func NewRateLimiter() *RateLimiter {
	return newRateLimiter(rateLimitMax)
}

func newRateLimiter(max int) *RateLimiter {
	return &RateLimiter{buckets: make(map[string]*tokenBucket), max: max}
}

// Allow checks whether a request from the given token is allowed.
func (rl *RateLimiter) Allow(token string) bool {
	if token == "" {
		return true // no token = not yet authenticated, allow
	}
	now := time.Now()
	rl.mu.Lock()
	defer rl.mu.Unlock()
	// Periodically prune expired buckets so the map cannot grow unbounded
	// across many distinct tokens/sessions.
	if len(rl.buckets) > 1024 {
		for k, v := range rl.buckets {
			if now.After(v.resetAt) {
				delete(rl.buckets, k)
			}
		}
	}
	b, ok := rl.buckets[token]
	if !ok || now.After(b.resetAt) {
		rl.buckets[token] = &tokenBucket{count: 1, resetAt: now.Add(rateLimitWindow)}
		return true
	}
	if b.count >= rl.max {
		return false
	}
	b.count++
	return true
}

// validateHMAC checks the X-Suwu-Signature and X-Suwu-Timestamp headers.
// Returns true if the signature is valid.
func validateHMAC(cfg *auth.Config, r *http.Request) bool {
	sig := r.Header.Get("X-Suwu-Signature")
	ts := r.Header.Get("X-Suwu-Timestamp")
	if sig == "" || ts == "" {
		return false
	}
	if cfg.SigningKey == nil {
		return false
	}
	// Validate timestamp is within 60 seconds.
	if !auth.ValidateTimestamp(ts, 60*time.Second) {
		return false
	}
	return auth.ValidateSignature(cfg.SigningKey, r.Method, r.URL.Path, ts, sig)
}

// validateRequest is a helper that validates an API request and writes an
// error response if unauthorized. Accepts HMAC signatures, query tokens,
// and Authorization headers. Returns the caller's session id (the rate-limit
// key) or "" if failed.
func (s *Server) validateRequest(w http.ResponseWriter, r *http.Request) string {
	cfg := s.cfg
	// 1. Try HMAC signature first (most secure — raw token never sent). HMAC is
	// tied to the per-run key, which only this process knows, so it identifies
	// the server rather than a device.
	if validateHMAC(cfg, r) {
		// HMAC valid — check rate limit.
		if !s.validateRequestRateLimit(w, r, cfg.Token) {
			return ""
		}
		s.clients.Touch(r.RemoteAddr)
		return "hmac"
	}

	// 2. Fall back to token-based auth.
	token := r.URL.Query().Get("token")
	slog.Debug("validateRequest", "host", r.Host, "origin", r.Header.Get("Origin"),
		"hasQueryToken", token != "", "hasAuthHeader", r.Header.Get("Authorization") != "",
		"allowedHosts", cfg.AllowedHosts)
	d, validated := auth.ValidateAPIRequest(cfg, r.Host, r.Header.Get("Origin"), r.Header.Get("Authorization"), token)
	if !d.OK {
		slog.Debug("validateRequest FAILED", "status", d.Status, "reason", d.Reason,
			"host", r.Host, "origin", r.Header.Get("Origin"))
		writePlain(w, d.Status, d.Reason)
		return ""
	}

	// Check rate limit, keyed by the session so one busy device cannot spend
	// another's budget.
	if !s.validateRequestRateLimit(w, r, validated) {
		return ""
	}

	s.clients.Touch(r.RemoteAddr)
	return validated
}

// validateRequestRateLimit checks rate limits for destructive operations.
func (s *Server) validateRequestRateLimit(w http.ResponseWriter, r *http.Request, key string) bool {
	// The REST helper talks to the network on the user's behalf; give it a
	// higher, dedicated budget.
	if strings.HasPrefix(r.URL.Path, "/api/rest/") {
		if !s.restLimit.Allow(key) {
			slog.Warn("rest rate limit exceeded", "path", r.URL.Path, "remote", r.RemoteAddr)
			writePlain(w, http.StatusTooManyRequests, "Rate limit exceeded")
			return false
		}
		return true
	}

	// The live-wallpaper endpoints also fetch third-party origins on the user's
	// behalf, so they get their own outbound budget.
	if strings.HasPrefix(r.URL.Path, lives2dRoutePrefix) {
		if !s.livesLimit.Allow(key) {
			slog.Warn("lives2d rate limit exceeded", "path", r.URL.Path, "remote", r.RemoteAddr)
			writePlain(w, http.StatusTooManyRequests, "Rate limit exceeded")
			return false
		}
		return true
	}

	// Only rate-limit destructive endpoints. Forward status/ports reads are
	// polled by the UI, so GETs don't spend that budget.
	destructive := strings.HasPrefix(r.URL.Path, "/api/file/") ||
		strings.HasPrefix(r.URL.Path, "/api/dropbox/") ||
		strings.HasPrefix(r.URL.Path, "/api/update/") ||
		(strings.HasPrefix(r.URL.Path, "/api/forward/") && r.Method != http.MethodGet)
	if !destructive {
		return true
	}
	if !s.rateLimit.Allow(key) {
		slog.Warn("rate limit exceeded", "path", r.URL.Path, "remote", r.RemoteAddr)
		writePlain(w, http.StatusTooManyRequests, "Rate limit exceeded")
		return false
	}
	return true
}

func (s *Server) handleToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		writePlain(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}

	d, grant := auth.AuthorizeTokenRequest(s.cfg, r.Host, r.Header.Get("Origin"), r.Header.Get("Authorization"))
	if !d.OK {
		writePlain(w, d.Status, d.Reason)
		return
	}
	// The one endpoint that accepts a password gets its own budget: a fast
	// guesser must not be able to try thousands of passwords a minute.
	if grant.Password && !s.tokenLimit.Allow(r.RemoteAddr) {
		slog.Warn("token rate limit exceeded", "remote", r.RemoteAddr)
		writePlain(w, http.StatusTooManyRequests, "Rate limit exceeded")
		return
	}
	s.clients.Touch(r.RemoteAddr)

	token, session, err := s.grantToken(grant, r)
	if err != nil {
		slog.Error("token grant failed", "error", err)
		writePlain(w, http.StatusInternalServerError, "Internal Server Error")
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	body, err := json.Marshal(map[string]any{"token": token, "session": session})
	if err != nil {
		writePlain(w, http.StatusInternalServerError, "Internal Server Error")
		return
	}
	_, _ = w.Write(body)
}

// grantToken turns a /api/token decision into a credential.
//
// A caller presenting a live session gets that session renewed and the same
// token back — this is what lets a phone reopen without the password, and why
// the desktop is no longer logged out by it. A caller presenting the password
// gets a brand-new session, so the two devices never share a credential again.
func (s *Server) grantToken(grant auth.TokenGrant, r *http.Request) (string, *auth.Session, error) {
	if grant.Password {
		session, token, err := auth.NewSession(sessionLabel(r), time.Now())
		if err != nil {
			return "", nil, err
		}
		s.cfg.Sessions.Add(session)
		slog.Debug("session created", "id", session.ID, "label", session.Label)
		return token, session, nil
	}
	// A legacy per-run token cannot be renewed (its secret is the token itself
	// and it is not in the registry): replace it with a session now, which is
	// the upgrade path for every browser that was already signed in.
	if grant.Session != nil && grant.Session.Legacy {
		session, token, err := auth.NewSession(sessionLabel(r), time.Now())
		if err != nil {
			return "", nil, err
		}
		s.cfg.Sessions.Add(session)
		return token, session, nil
	}
	session := grant.Session
	if session == nil {
		return "", nil, auth.ErrNoSession
	}
	return grant.Token, session, nil
}

// sessionLabel names a device from its request: a User-Agent summary plus
// whether it is an installed app. The client never supplies this.
func sessionLabel(r *http.Request) string {
	ua := strings.ToLower(r.Header.Get("User-Agent"))
	device := "Unknown device"
	switch {
	case strings.Contains(ua, "iphone"):
		device = "iPhone"
	case strings.Contains(ua, "ipad"):
		device = "iPad"
	case strings.Contains(ua, "android"):
		device = "Android"
	case strings.Contains(ua, "macintosh"), strings.Contains(ua, "mac os"):
		device = "Mac"
	case strings.Contains(ua, "windows"):
		device = "Windows"
	case strings.Contains(ua, "linux"):
		device = "Linux"
	}
	browser := "Browser"
	switch {
	case strings.Contains(ua, "edg/"):
		browser = "Edge"
	case strings.Contains(ua, "chrome/"), strings.Contains(ua, "crios/"):
		browser = "Chrome"
	case strings.Contains(ua, "firefox/"):
		browser = "Firefox"
	case strings.Contains(ua, "safari/"):
		browser = "Safari"
	}
	label := device + " · " + browser
	// An installed PWA sends the app's own name in the User-Agent on iOS and
	// runs without browser chrome; the standalone flag is the honest hint we
	// have server-side.
	if strings.Contains(ua, "suwu") {
		label += " (installed)"
	}
	return label
}

// tokenRateLimitMax bounds password attempts per window per address.
const tokenRateLimitMax = 20

const maxFileEntries = 1000

type fileEntry struct {
	Name    string `json:"name"`
	IsDir   bool   `json:"isDir"`
	Size    int64  `json:"size"`
	ModTime string `json:"modTime"`
}

type fileListResponse struct {
	Path    string      `json:"path"`
	Entries []fileEntry `json:"entries"`
}

// handleFiles returns the directory listing for a given path.
// GET /api/files?path=/home/user
func (s *Server) handleFiles(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writePlain(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}

	if s.validateRequest(w, r) == "" {
		return
	}

	dirPath := r.URL.Query().Get("path")
	if dirPath == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			home = "/"
		}
		dirPath = home
	}

	dirPath = filepath.Clean(dirPath)

	info, err := os.Stat(dirPath)
	if err != nil {
		if os.IsNotExist(err) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "path not found"})
		} else {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "cannot access path"})
		}
		return
	}
	if !info.IsDir() {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "path is not a directory"})
		return
	}

	entries, err := os.ReadDir(dirPath)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "cannot read directory"})
		return
	}

	result := make([]fileEntry, 0, len(entries))
	for _, e := range entries {
		if len(result) >= maxFileEntries {
			break
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		result = append(result, fileEntry{
			Name:    e.Name(),
			IsDir:   e.IsDir(),
			Size:    fi.Size(),
			ModTime: fi.ModTime().UTC().Format(time.RFC3339),
		})
	}

	resp := fileListResponse{Path: dirPath, Entries: result}
	writeJSON(w, http.StatusOK, resp)
}

// handleHome returns the current user's home directory.
// GET /api/home
func (s *Server) handleHome(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writePlain(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}

	if s.validateRequest(w, r) == "" {
		return
	}

	home, err := os.UserHomeDir()
	if err != nil {
		home = "/"
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": home})
}

// handleFile serves the contents of a single file.
// GET /api/file?path=/path/to/file&token=<session-token>
func (s *Server) handleFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writePlain(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}

	if s.validateRequest(w, r) == "" {
		return
	}

	filePath := r.URL.Query().Get("path")
	if filePath == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "path parameter required"})
		return
	}

	filePath = filepath.Clean(filePath)

	info, err := os.Stat(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "file not found"})
		} else {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "cannot access file"})
		}
		return
	}
	if info.IsDir() {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "path is a directory"})
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// Expose millisecond mtime for optimistic-concurrency saves; Last-Modified
	// only has second precision.
	w.Header().Set("X-Suwu-Mtime-Ms", strconv.FormatInt(info.ModTime().UnixMilli(), 10))

	// If ?download=true, force Content-Disposition: attachment so the browser
	// saves the file instead of trying to display it inline.
	if r.URL.Query().Get("download") == "true" {
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filepath.Base(filePath)))
	}

	http.ServeFile(w, r, filePath)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writePlain(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(msg))
}

func atoiDefault(s string, def int) int {
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return def
	}
	return n
}

// handleFileRename renames a file or directory.
// POST /api/file/rename { "path": "/path/to/file", "newName": "new-name" }
func (s *Server) handleFileRename(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writePlain(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}

	if s.validateRequest(w, r) == "" {
		return
	}

	var req struct {
		Path    string `json:"path"`
		NewName string `json:"newName"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}

	if req.Path == "" || req.NewName == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "path and newName are required"})
		return
	}

	// Sanitize: prevent path traversal in newName
	if strings.Contains(req.NewName, "/") || strings.Contains(req.NewName, "\\") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid name"})
		return
	}

	oldPath := filepath.Clean(req.Path)
	newPath := filepath.Join(filepath.Dir(oldPath), req.NewName)

	if err := os.Rename(oldPath, newPath); err != nil {
		slog.Error("rename failed", "path", oldPath, "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": fmt.Sprintf("rename failed: %v", err)})
		return
	}

	slog.Debug("file renamed", "from", oldPath, "to", newPath)
	writeJSON(w, http.StatusOK, map[string]string{"path": newPath})
}

// handleFileDelete deletes a file or directory.
// POST /api/file/delete { "path": "/path/to/file" }
func (s *Server) handleFileDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writePlain(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}

	if s.validateRequest(w, r) == "" {
		return
	}

	var req struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}

	if req.Path == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "path is required"})
		return
	}

	filePath := filepath.Clean(req.Path)

	// Prevent deleting root or home
	if filePath == "/" || filePath == filepath.Dir(filePath) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "cannot delete root directory"})
		return
	}

	if err := os.RemoveAll(filePath); err != nil {
		slog.Error("delete failed", "path", filePath, "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": fmt.Sprintf("delete failed: %v", err)})
		return
	}

	slog.Debug("file deleted", "path", filePath)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// handleFileChmod changes file permissions.
// POST /api/file/chmod { "path": "/path/to/file", "mode": "755" }
func (s *Server) handleFileChmod(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writePlain(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}

	if s.validateRequest(w, r) == "" {
		return
	}

	var req struct {
		Path string `json:"path"`
		Mode string `json:"mode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}

	if req.Path == "" || req.Mode == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "path and mode are required"})
		return
	}

	// Parse octal mode
	mode, err := strconv.ParseUint(req.Mode, 8, 32)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid mode format (use octal, e.g., 755)"})
		return
	}

	filePath := filepath.Clean(req.Path)
	if err := os.Chmod(filePath, fs.FileMode(mode)); err != nil {
		slog.Error("chmod failed", "path", filePath, "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": fmt.Sprintf("chmod failed: %v", err)})
		return
	}

	slog.Debug("file mode changed", "path", filePath, "mode", req.Mode)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleFileMkdir creates a new directory.
// POST /api/file/mkdir { "path": "/path/to/new-dir" }
func (s *Server) handleFileMkdir(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writePlain(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}

	if s.validateRequest(w, r) == "" {
		return
	}

	var req struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}

	if req.Path == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "path is required"})
		return
	}

	dirPath := filepath.Clean(req.Path)

	if err := os.MkdirAll(dirPath, 0755); err != nil {
		slog.Error("mkdir failed", "path", dirPath, "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": fmt.Sprintf("mkdir failed: %v", err)})
		return
	}

	slog.Debug("directory created", "path", dirPath)
	writeJSON(w, http.StatusOK, map[string]string{"path": dirPath})
}

// handleFileChown changes file ownership.
// POST /api/file/chown { "path": "/path/to/file", "uid": 1000, "gid": 1000 }
func (s *Server) handleFileChown(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writePlain(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}

	if s.validateRequest(w, r) == "" {
		return
	}

	var req struct {
		Path string `json:"path"`
		UID  int    `json:"uid"`
		GID  int    `json:"gid"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}

	if req.Path == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "path is required"})
		return
	}

	filePath := filepath.Clean(req.Path)

	// Use chown command since os.Chown requires root
	cmd := exec.Command("chown", fmt.Sprintf("%d:%d", req.UID, req.GID), filePath)
	if output, err := cmd.CombinedOutput(); err != nil {
		slog.Error("chown failed", "path", filePath, "error", err, "output", string(output))
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": fmt.Sprintf("chown failed: %v", err)})
		return
	}

	slog.Debug("file ownership changed", "path", filePath, "uid", req.UID, "gid", req.GID)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleFileUpload uploads files to a directory.
// POST /api/file/upload (multipart/form-data)
// Fields: path (directory), file (uploaded file)
func (s *Server) handleFileUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writePlain(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}

	if s.validateRequest(w, r) == "" {
		return
	}

	// Parse multipart form (max 100MB)
	if err := r.ParseMultipartForm(100 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to parse upload form"})
		return
	}

	dirPath := r.FormValue("path")
	if dirPath == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "path is required"})
		return
	}

	dirPath = filepath.Clean(dirPath)
	info, err := os.Stat(dirPath)
	if err != nil || !info.IsDir() {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "path is not a directory"})
		return
	}

	file, handler, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "no file provided"})
		return
	}
	defer file.Close()

	// Sanitize filename
	filename := filepath.Base(handler.Filename)
	if filename == "." || filename == ".." {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid filename"})
		return
	}
	if err := winname.Guard(filename); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	dstPath := filepath.Join(dirPath, filename)

	// Create destination file
	dst, err := os.Create(dstPath)
	if err != nil {
		slog.Error("upload create failed", "path", dstPath, "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": fmt.Sprintf("failed to create file: %v", err)})
		return
	}
	defer dst.Close()

	// Copy file contents
	written, err := io.Copy(dst, file)
	if err != nil {
		slog.Error("upload write failed", "path", dstPath, "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": fmt.Sprintf("failed to write file: %v", err)})
		return
	}

	slog.Debug("file uploaded", "path", dstPath, "size", written)
	writeJSON(w, http.StatusOK, map[string]any{
		"path": dstPath,
		"size": written,
	})
}

// handleServerInfo returns the server's start timestamp.
// GET /api/server-info
func (s *Server) handleServerInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writePlain(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}

	if s.validateRequest(w, r) == "" {
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{
		"startedAt": s.startedAt.UTC().Format(time.RFC3339),
	})
}

// handleFileDiff computes a unified diff between two files.
// GET /api/file/diff?file1=/path/to/a&file2=/path/to/b&token=<token>
func (s *Server) handleFileDiff(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writePlain(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}

	if s.validateRequest(w, r) == "" {
		return
	}

	file1 := r.URL.Query().Get("file1")
	file2 := r.URL.Query().Get("file2")
	if file1 == "" || file2 == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "file1 and file2 parameters required"})
		return
	}

	file1 = filepath.Clean(file1)
	file2 = filepath.Clean(file2)

	if _, err := os.Stat(file1); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": fmt.Sprintf("file1 not found: %v", err)})
		return
	}
	if _, err := os.Stat(file2); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": fmt.Sprintf("file2 not found: %v", err)})
		return
	}

	cmd := exec.Command("diff", "-u", "--", file1, file2)
	out, err := cmd.CombinedOutput()
	// diff exits 1 when files differ — that's not an error for us.
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() > 1 {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": string(out)})
			return
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"diff": string(out), "file1": file1, "file2": file2})
}

// ── Dropbox handlers ───────────────────────────────────────────────

func (s *Server) dropboxDir() (string, error) {
	return dropbox.Dir(s.dataDir)
}

// handleDropboxList returns all files in the dropbox.
// GET /api/dropbox/list?token=<token>
func (s *Server) handleDropboxList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writePlain(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	if s.validateRequest(w, r) == "" {
		return
	}

	dir, err := s.dropboxDir()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	entries, err := dropbox.List(dir)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"path":    dir,
		"entries": entries,
	})
}

// handleDropboxUpload uploads a file to the dropbox.
// POST /api/dropbox/upload (multipart/form-data)
func (s *Server) handleDropboxUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writePlain(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	if s.validateRequest(w, r) == "" {
		return
	}

	dir, err := s.dropboxDir()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	// Parse multipart form (max 100MB).
	if err := r.ParseMultipartForm(100 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to parse upload form"})
		return
	}

	file, handler, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "no file provided"})
		return
	}
	defer file.Close()

	filename := filepath.Base(handler.Filename)
	if filename == "." || filename == ".." {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid filename"})
		return
	}
	if err := winname.Guard(filename); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	dest, err := dropbox.Upload(dir, filename, file)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"path": dest,
		"size": handler.Size,
	})
}

// handleDropboxDelete deletes a single file from the dropbox.
// DELETE /api/dropbox/delete?name=<filename>&token=<token>
func (s *Server) handleDropboxDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		w.Header().Set("Allow", "DELETE")
		writePlain(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	if s.validateRequest(w, r) == "" {
		return
	}

	dir, err := s.dropboxDir()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	name := r.URL.Query().Get("name")
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name parameter required"})
		return
	}

	if err := dropbox.Delete(dir, name); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// handleDropboxSpace returns total space used and file count.
// GET /api/dropbox/space?token=<token>
func (s *Server) handleDropboxSpace(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writePlain(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	if s.validateRequest(w, r) == "" {
		return
	}

	dir, err := s.dropboxDir()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	info, err := dropbox.SpaceUsed(dir)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	writeJSON(w, http.StatusOK, info)
}

// handleDropboxCleanup deletes oldest files until space is under target.
// POST /api/dropbox/cleanup?target=<bytes>&token=<token>
func (s *Server) handleDropboxCleanup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writePlain(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	if s.validateRequest(w, r) == "" {
		return
	}

	dir, err := s.dropboxDir()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	targetStr := r.URL.Query().Get("target")
	if targetStr == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "target parameter required"})
		return
	}

	target, err := strconv.ParseInt(targetStr, 10, 64)
	if err != nil || target < 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid target value"})
		return
	}

	deleted, err := dropbox.Cleanup(dir, target)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"deleted": deleted,
	})
}
