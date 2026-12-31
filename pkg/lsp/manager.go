package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// wsConn is the slice of coder/websocket.Conn the manager uses; tests and the
// server handler both satisfy it.
type wsConn interface {
	Read(ctx context.Context) (websocket.MessageType, []byte, error)
	Write(ctx context.Context, typ websocket.MessageType, data []byte) error
	Close(code websocket.StatusCode, reason string) error
	CloseNow() error
}

const (
	// maxMessageBytes bounds one JSON-RPC message in either direction. A
	// diagnostics push on a huge file is the biggest thing that legitimately
	// travels; anything past this is a broken peer, not a message.
	maxMessageBytes = 32 << 20
	// maxSessions caps concurrent language servers per server process, so a
	// leaked socket can never accumulate processes without bound.
	maxSessions = 32
)

// MaxMessageBytes is the largest JSON-RPC message the bridge accepts in
// either direction (server config sets the read limit from it).
const MaxMessageBytes = maxMessageBytes

var paneRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// Manager owns every running language server, keyed by tile pane. One process
// per pane: closing a pane takes its server with it, and a second connection
// for the same pane replaces the first.
type Manager struct {
	mu         sync.Mutex
	sessions   map[string]*Session
	cat        *Catalog
	dataDir    string
	shutdownGr time.Duration
	killGr     time.Duration
}

// NewManager builds a manager over the embedded catalog and a data dir. The
// catalog is loaded lazily so a parse failure surfaces on first attach, not at
// server start.
func NewManager(dataDir string) *Manager {
	return &Manager{
		sessions:   map[string]*Session{},
		dataDir:    dataDir,
		shutdownGr: 5 * time.Second,
		killGr:     5 * time.Second,
	}
}

func (m *Manager) catalog() (*Catalog, error) {
	if m.cat != nil {
		return m.cat, nil
	}
	cat, err := Builtin()
	if err != nil {
		return nil, err
	}
	m.cat = cat
	return cat, nil
}

// stderrTail keeps the last lines a language server wrote to stderr, so a
// crash can be explained to the browser instead of the bare "closed its
// stdio" that an EOF alone gives.
type stderrTail struct {
	mu    sync.Mutex
	lines []string
}

const stderrTailLines = 6

func (t *stderrTail) Line(line string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lines = append(t.lines, line)
	if len(t.lines) > stderrTailLines {
		t.lines = t.lines[len(t.lines)-stderrTailLines:]
	}
}

func (t *stderrTail) Text() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.Join(t.lines, "; ")
}

// Session is one running language server bound to one pane.
type Session struct {
	mgr  *Manager
	pane string
	lang string
	root string
	cmd  *exec.Cmd
	// stdin/stdout are the language server's stdio pipes; writes to stdin are
	// serialized by the pump that owns them.
	stdin  io.WriteCloser
	stdout io.ReadCloser
	// stderr collects the server's last stderr lines for crash explanations.
	stderr *stderrTail
	// exited is closed when cmd.Wait has returned: the process is gone and
	// reaped, whatever the reason.
	exited chan struct{}

	closeOnce sync.Once
}

// Attach validates the request, spawns the language server and pumps JSON-RPC
// between the WebSocket and the server's stdio until the socket closes or the
// context is done. It blocks for the life of the session.
//
// Teardown is authoritative and server-side: a browser that vanishes without a
// goodbye still gets its process shut down. On detach the manager asks the
// server to shut down (shutdown + exit), waits shutdownGr, then SIGTERM, waits
// killGr, then SIGKILL.
func (m *Manager) Attach(ctx context.Context, conn wsConn, pane, lang, root string) error {
	if !paneRe.MatchString(pane) {
		return fmt.Errorf("invalid pane %q", pane)
	}
	if root == "" || !filepath.IsAbs(root) {
		return fmt.Errorf("root must be an absolute path")
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("root %q is not a directory", root)
	}
	cat, err := m.catalog()
	if err != nil {
		return err
	}
	srv, ok := cat.FindForLanguage(lang)
	if !ok {
		return fmt.Errorf("no language server for %q", lang)
	}
	stamp, err := ReadStamp(m.dataDir, srv.Name)
	if err != nil {
		if errors.Is(err, ErrNoStamp) {
			return fmt.Errorf("%s is not installed", srv.Name)
		}
		return err
	}
	bin := filepath.Join(ServerDir(m.dataDir, srv.Name), stamp.Bin)
	if _, err := os.Lstat(bin); err != nil {
		return fmt.Errorf("%s binary is missing at %s", srv.Name, bin)
	}

	m.mu.Lock()
	if len(m.sessions) >= maxSessions {
		m.mu.Unlock()
		return fmt.Errorf("too many language servers running")
	}
	if old, ok := m.sessions[pane]; ok {
		m.mu.Unlock()
		// A reload or a second tile for the same pane: the old server is
		// stale, tear it down and start fresh.
		old.TearDown(context.Background())
		m.mu.Lock()
	}
	sess := &Session{
		mgr:    m,
		pane:   pane,
		lang:   lang,
		root:   root,
		stderr: &stderrTail{},
		exited: make(chan struct{}),
	}
	m.sessions[pane] = sess
	m.mu.Unlock()

	cmd := exec.Command(bin, srv.Args...)
	cmd.Dir = root
	cmd.Env = m.childEnv(srv)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		m.remove(pane)
		return fmt.Errorf("start %s: %w", srv.Name, err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		m.remove(pane)
		return fmt.Errorf("start %s: %w", srv.Name, err)
	}
	cmd.Stderr = stderrLogger{server: srv.Name, tail: sess.stderr}
	if err := cmd.Start(); err != nil {
		m.remove(pane)
		return fmt.Errorf("start %s: %w", srv.Name, err)
	}
	sess.cmd = cmd
	sess.stdin = stdin
	sess.stdout = stdout

	// Announce the session to the browser: which server (and version) sits
	// behind this socket, so the UI can label its status chip.
	_ = conn.Write(ctx, websocket.MessageText, mustJSON(map[string]any{
		"__suwu":  "start",
		"server":  srv.Name,
		"version": stamp.Version,
	}))

	go func() {
		err := cmd.Wait()
		close(sess.exited)
		if err != nil {
			slog.Warn("language server exited", "server", srv.Name, "pane", pane, "error", err)
		} else {
			slog.Info("language server exited", "server", srv.Name, "pane", pane)
		}
		// Unregister only if this session is still the pane's: a replacement
		// may have been registered while we were tearing down.
		m.remove(pane, sess)
	}()

	err = sess.pump(ctx, conn)
	// Remove synchronously too: when Attach returns, the session must be
	// gone, not merely on its way out. remove() is idempotent.
	m.remove(pane, sess)
	return err
}

// childEnv resolves the server's toolchain prerequisites — honouring the
// user's toolpath overrides — and builds the child's environment from them,
// so gopls & co can shell out to their toolchain even when the daemon itself
// runs under a minimal systemd PATH.
func (m *Manager) childEnv(srv *Server) []string {
	overrides := LoadToolOverrides(m.dataDir)
	home, _ := os.UserHomeDir()
	return childEnv(os.Environ(), resolveTools(srv.Requires, overrides), home)
}

// pump runs the two directions until the socket ends, then tears the server
// down. It is the only place a session ends.
func (s *Session) pump(ctx context.Context, conn wsConn) error {
	defer func() {
		s.TearDown(context.Background())
		// CloseNow, not Close: the peer may be gone (that is what ended the
		// session), and a polite close handshake would wait for a goodbye
		// that never comes.
		conn.CloseNow()
	}()

	// server -> browser: framed JSON-RPC messages from the server's stdout,
	// one WebSocket text frame per message.
	serverDone := make(chan error, 1)
	go func() {
		r := bufio.NewReader(s.stdout)
		for {
			msg, err := readMessage(r)
			if err != nil {
				serverDone <- err
				return
			}
			if err := conn.Write(ctx, websocket.MessageText, msg); err != nil {
				serverDone <- err
				return
			}
		}
	}()

	// browser -> server: one JSON-RPC message per text frame, framed on the
	// way in. A process that dies mid-conversation ends the session too.
	frames := make(chan []byte, 8)
	readErr := make(chan error, 1)
	go func() {
		for {
			typ, data, err := conn.Read(ctx)
			if err != nil {
				readErr <- err
				return
			}
			if typ != websocket.MessageText {
				continue
			}
			frames <- data
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-readErr:
			// The browser is gone (or the socket broke): that is the detach
			// signal the plan says the server must act on. A close frame of
			// any status is a detach; anything else is a transport error.
			if status := websocket.CloseStatus(err); status >= 0 {
				return nil
			}
			return err
		case err := <-serverDone:
			// The language server died on its own. Announce it — with the last
			// stderr lines when there are any, since "closed its stdio" alone
			// never explains a startup crash — and end the session; the client
			// decides whether to reconnect.
			reason := errString(err)
			if s.stderr != nil {
				if tail := s.stderr.Text(); tail != "" {
					reason = fmt.Sprintf("%s (server stderr: %s)", reason, tail)
				}
			}
			_ = conn.Write(ctx, websocket.MessageText, mustJSON(map[string]any{
				"__suwu": "close",
				"reason": reason,
			}))
			return nil
		case data := <-frames:
			if err := writeMessage(s.stdin, data); err != nil {
				return err
			}
		}
	}
}

// TearDown stops the language server: a polite shutdown + exit, then SIGTERM,
// then SIGKILL. It is idempotent and safe to call from any goroutine; the
// process is always reaped (cmd.Wait runs in Attach).
func (s *Session) TearDown(ctx context.Context) {
	s.closeOnce.Do(func() {
		if s.cmd == nil || s.cmd.Process == nil {
			return
		}
		// Ask the server to shut down politely. If it does not answer (or the
		// write fails because it is already gone), escalate on the timers.
		_ = writeMessage(s.stdin, mustJSON(map[string]any{
			"jsonrpc": "2.0", "id": "__shutdown", "method": "shutdown",
		}))
		_ = writeMessage(s.stdin, mustJSON(map[string]any{
			"jsonrpc": "2.0", "method": "exit",
		}))
		_ = s.stdin.Close()

		select {
		case <-s.exited:
			return
		case <-time.After(s.mgr.shutdownGr):
		}
		slog.Info("language server did not exit; sending SIGTERM", "pane", s.pane)
		_ = s.cmd.Process.Signal(os.Interrupt)
		select {
		case <-s.exited:
			return
		case <-time.After(s.mgr.killGr):
		}
		slog.Warn("language server ignored SIGTERM; sending SIGKILL", "pane", s.pane)
		_ = s.cmd.Process.Kill()
		<-s.exited
	})
}

func (m *Manager) remove(pane string, sess ...*Session) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cur, ok := m.sessions[pane]; ok {
		if len(sess) == 0 || cur == sess[0] {
			delete(m.sessions, pane)
		}
	}
}

// Active reports how many language servers are running; tests and logs use it.
func (m *Manager) Active() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sessions)
}

// stderrLogger forwards a language server's stderr to the server log, tagged
// with which server produced it, and keeps the last lines for crash reports.
type stderrLogger struct {
	server string
	tail   *stderrTail
}

func (l stderrLogger) Write(p []byte) (int, error) {
	for _, line := range strings.Split(strings.TrimRight(string(p), "\n"), "\n") {
		if line != "" {
			slog.Debug("language server stderr", "server", l.server, "line", line)
			if l.tail != nil {
				l.tail.Line(line)
			}
		}
	}
	return len(p), nil
}

// readMessage reads one Content-Length framed JSON-RPC message.
func readMessage(r *bufio.Reader) ([]byte, error) {
	length := -1
	for {
		line, err := r.ReadSlice('\n')
		if err != nil {
			return nil, err
		}
		trimmed := strings.TrimRight(string(line), "\r\n")
		if trimmed == "" {
			break
		}
		name, value, ok := strings.Cut(trimmed, ":")
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(name), "Content-Length") {
			n, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil || n < 0 {
				return nil, fmt.Errorf("bad Content-Length %q", value)
			}
			length = n
		}
	}
	if length < 0 {
		return nil, errors.New("message has no Content-Length")
	}
	if length > maxMessageBytes {
		return nil, fmt.Errorf("message larger than %d MiB", maxMessageBytes>>20)
	}
	buf := make([]byte, length)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

// writeMessage frames one JSON-RPC message for the server's stdin.
func writeMessage(w io.Writer, msg []byte) error {
	if _, err := fmt.Fprintf(w, "Content-Length: %d\r\n\r\n", len(msg)); err != nil {
		return err
	}
	_, err := w.Write(msg)
	return err
}

func mustJSON(v any) []byte {
	out, err := json.Marshal(v)
	if err != nil {
		return []byte(`{"jsonrpc":"2.0"}`)
	}
	return out
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return "language server closed its stdio"
	}
	return err.Error()
}
