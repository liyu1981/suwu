package lsp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// fakeBin is the compiled testdata/fakelsp binary, built once per test run.
var fakeBin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "fakelsp")
	if err != nil {
		panic(err)
	}
	fakeBin = filepath.Join(dir, "fakelsp")
	build := exec.Command("go", "build", "-o", fakeBin, "./testdata/fakelsp")
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		panic("build fakelsp: " + err.Error())
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// testManager returns a Manager wired to a catalog with one "fake" server
// whose binary is fakelsp, installed into dataDir. Teardown timers are
// shortened so the escalation paths run fast.
func testManager(t *testing.T, dataDir string) *Manager {
	t.Helper()
	dir := ServerDir(dataDir, "fake")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fake"), mustRead(fakeBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeStamp(dataDir, Stamp{
		Schema: StampSchema, Name: "fake", Version: "0.0.1",
		GOOS: "linux", GOARCH: "amd64", Bin: "fake",
	}); err != nil {
		t.Fatal(err)
	}
	m := NewManager(dataDir)
	m.cat = &Catalog{Schema: 1, Servers: []Server{{
		Name:      "fake",
		Label:     "Fake",
		Version:   "0.0.1",
		Languages: []string{"fake"},
		Bin:       "fake",
	}}}
	m.shutdownGr = 150 * time.Millisecond
	m.killGr = 150 * time.Millisecond
	return m
}

// replaceFakeWithScript swaps the installed fake binary for a shell wrapper
// that sets fakelsp's behaviour flags before exec'ing it.
func replaceFakeWithScript(t *testing.T, dataDir, envs string) {
	t.Helper()
	script := "#!/bin/sh\nexport " + envs + "\nexec " + fakeBin + "\n"
	if err := os.WriteFile(filepath.Join(ServerDir(dataDir, "fake"), "fake"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func mustRead(path string) []byte {
	b, err := os.ReadFile(path)
	if err != nil {
		panic(err)
	}
	return b
}

// wsHarness dials a Manager.Attach over a real WebSocket and records what
// Attach returned.
type wsHarness struct {
	dial      func(pane, lang, root string) (*websocket.Conn, *http.Response)
	attachErr <-chan error
}

func startWS(t *testing.T, m *Manager) wsHarness {
	t.Helper()
	attachErr := make(chan error, 1)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		attachErr <- m.Attach(r.Context(), conn, r.URL.Query().Get("pane"), r.URL.Query().Get("lang"), r.URL.Query().Get("root"))
		conn.CloseNow()
	}))
	t.Cleanup(up.Close)
	dial := func(pane, lang, root string) (*websocket.Conn, *http.Response) {
		u := "ws" + strings.TrimPrefix(up.URL, "http") + "?pane=" + pane + "&lang=" + lang + "&root=" + root
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		conn, resp, err := websocket.Dial(ctx, u, nil)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		return conn, resp
	}
	return wsHarness{dial: dial, attachErr: attachErr}
}

func TestAttachHandshakeAndCleanDetach(t *testing.T) {
	dataDir := t.TempDir()
	root := t.TempDir()
	m := testManager(t, dataDir)
	h := startWS(t, m)

	conn, resp := h.dial("pane1", "fake", root)
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("upgrade failed: %d", resp.StatusCode)
	}

	// initialize -> result with capabilities. The bridge announces the server
	// with a control frame first; skip it.
	initReq := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{}}}`
	if err := conn.Write(context.Background(), websocket.MessageText, []byte(initReq)); err != nil {
		t.Fatal(err)
	}
	var data []byte
	var sawStart bool
	for {
		_, frame, err := conn.Read(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(frame), "__suwu") {
			// The bridge announces the server before anything else.
			var ctrl struct {
				Suwu   string `json:"__suwu"`
				Server string `json:"server"`
			}
			if json.Unmarshal(frame, &ctrl) == nil && ctrl.Suwu == "start" && ctrl.Server == "fake" {
				sawStart = true
			}
			continue
		}
		data = frame
		break
	}
	if !sawStart {
		t.Fatal("no start announcement frame")
	}
	var msg struct {
		ID     int `json:"id"`
		Result struct {
			Capabilities map[string]any `json:"capabilities"`
		} `json:"result"`
	}
	if err := json.Unmarshal(data, &msg); err != nil {
		t.Fatalf("bad response %q: %v", data, err)
	}
	if msg.ID != 1 || msg.Result.Capabilities == nil {
		t.Fatalf("unexpected response: %q", data)
	}

	// Detach: closing the socket must take the process with it.
	if err := conn.Close(websocket.StatusNormalClosure, "bye"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-h.attachErr:
		if err != nil {
			t.Fatalf("Attach: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Attach did not return after detach")
	}
	if m.Active() != 0 {
		t.Fatal("session still active after detach")
	}
}

// attachAndReadEnv drives a full attach handshake and returns the env fakelsp
// reported seeing at start (FAKE_ENV_FILE). The fake server must already be
// wrapped with replaceFakeWithScript, and the manager's catalog entry must
// carry the Requires under test.
func attachAndReadEnv(t *testing.T, m *Manager, root, envFile string) map[string]string {
	t.Helper()
	h := startWS(t, m)
	conn, resp := h.dial("pane1", "fake", root)
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("upgrade failed: %d", resp.StatusCode)
	}
	initReq := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{}}}`
	if err := conn.Write(context.Background(), websocket.MessageText, []byte(initReq)); err != nil {
		t.Fatal(err)
	}
	// Wait for the initialize answer: fakelsp writes the env file at start,
	// before it reads anything, so the file exists by now.
	for {
		_, frame, err := conn.Read(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(frame), "__suwu") {
			break
		}
	}
	if err := conn.Close(websocket.StatusNormalClosure, "bye"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-h.attachErr:
		if err != nil {
			t.Fatalf("Attach: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Attach did not return after detach")
	}

	raw, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatal(err)
	}
	var env map[string]string
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("bad env file %q: %v", raw, err)
	}
	return env
}

func TestAttachInjectsToolchainIntoChildEnv(t *testing.T) {
	dataDir := t.TempDir()
	root := t.TempDir()
	m := testManager(t, dataDir)
	// The fake server needs a toolchain prerequisite for injection to kick in.
	m.cat.Servers[0].Requires = []string{"Go SDK 1.22+"}

	// Pin `go` through the env override so resolution is deterministic.
	toolchainDir := t.TempDir()
	fakeExec(t, filepath.Join(toolchainDir, "bin", "go"))
	t.Setenv("SUWU_GO", filepath.Join(toolchainDir, "bin", "go"))

	envFile := filepath.Join(t.TempDir(), "env.json")
	replaceFakeWithScript(t, dataDir, "FAKE_ENV_FILE="+envFile)

	env := attachAndReadEnv(t, m, root, envFile)
	sep := string(os.PathListSeparator)
	wantDir := filepath.Join(toolchainDir, "bin")
	if got := env["PATH"]; !strings.HasPrefix(got, wantDir+sep) {
		t.Errorf("PATH = %q, want it to start with %q", got, wantDir)
	}
	if got := env["PATH"]; !strings.HasSuffix(got, os.Getenv("PATH")) {
		t.Errorf("PATH = %q, want the daemon PATH preserved after the injected dir", got)
	}
	if _, ok := env["ASDF_DATA_DIR"]; ok {
		t.Errorf("ASDF_DATA_DIR set without a shim: %q", env["ASDF_DATA_DIR"])
	}
}

func TestAttachShimSetsAsdfDataDir(t *testing.T) {
	dataDir := t.TempDir()
	root := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	m := testManager(t, dataDir)
	m.cat.Servers[0].Requires = []string{"Go SDK 1.22+"}

	// A shim hit needs ASDF_DATA_DIR for the shim to find its installs.
	shim := filepath.Join(home, ".asdf", "shims", "go")
	fakeExec(t, shim)
	t.Setenv("SUWU_GO", shim)

	envFile := filepath.Join(t.TempDir(), "env.json")
	replaceFakeWithScript(t, dataDir, "FAKE_ENV_FILE="+envFile)

	env := attachAndReadEnv(t, m, root, envFile)
	if got := env["ASDF_DATA_DIR"]; got != filepath.Join(home, ".asdf") {
		t.Errorf("ASDF_DATA_DIR = %q, want %q", got, filepath.Join(home, ".asdf"))
	}
}

func TestDetachReapsServerThatIgnoresExit(t *testing.T) {
	dataDir := t.TempDir()
	root := t.TempDir()
	pidFile := filepath.Join(t.TempDir(), "pid")
	m := testManager(t, dataDir)
	replaceFakeWithScript(t, dataDir, "FAKE_IGNORE_EXIT=1 FAKE_PIDFILE="+pidFile)
	h := startWS(t, m)

	conn, _ := h.dial("pane1", "fake", root)
	pid := waitPid(t, pidFile)
	if err := conn.Close(websocket.StatusNormalClosure, "bye"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-h.attachErr:
		if err != nil {
			t.Fatalf("Attach: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Attach did not return")
	}
	assertProcessGone(t, pid)
}

func TestEscalatesToSigkill(t *testing.T) {
	dataDir := t.TempDir()
	root := t.TempDir()
	pidFile := filepath.Join(t.TempDir(), "pid")
	m := testManager(t, dataDir)
	replaceFakeWithScript(t, dataDir, "FAKE_IGNORE_EXIT=1 FAKE_IGNORE_TERM=1 FAKE_PIDFILE="+pidFile)
	h := startWS(t, m)

	conn, _ := h.dial("pane1", "fake", root)
	pid := waitPid(t, pidFile)
	if err := conn.Close(websocket.StatusNormalClosure, "bye"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-h.attachErr:
		if err != nil {
			t.Fatalf("Attach: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Attach did not return")
	}
	assertProcessGone(t, pid)
}

func TestServerCrashAnnouncesAndEndsSession(t *testing.T) {
	dataDir := t.TempDir()
	root := t.TempDir()
	m := testManager(t, dataDir)
	replaceFakeWithScript(t, dataDir, "FAKE_CRASH=1")
	h := startWS(t, m)

	conn, _ := h.dial("pane1", "fake", root)
	// The crash is announced as a control frame before the socket ends; the
	// bridge's start announcement may arrive first.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_, data, err := conn.Read(context.Background())
		if err != nil {
			break
		}
		var ctrl map[string]any
		if json.Unmarshal(data, &ctrl) == nil && ctrl["__suwu"] == "close" {
			break
		}
	}
	select {
	case err := <-h.attachErr:
		if err != nil {
			t.Fatalf("Attach: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Attach did not return after crash")
	}
	if m.Active() != 0 {
		t.Fatal("session still active after crash")
	}
}

func TestAttachValidation(t *testing.T) {
	dataDir := t.TempDir()
	root := t.TempDir()
	m := testManager(t, dataDir)

	cases := []struct{ pane, lang, root, want string }{
		{"../escape", "fake", root, "invalid pane"},
		{"pane1", "cobol", root, "no language server"},
		{"pane1", "fake", "relative", "absolute path"},
		{"pane1", "fake", filepath.Join(root, "missing"), "not a directory"},
	}
	for _, tc := range cases {
		err := m.Attach(context.Background(), nil, tc.pane, tc.lang, tc.root)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Attach(%q,%q,%q) = %v, want containing %q", tc.pane, tc.lang, tc.root, err, tc.want)
		}
	}

	// A server that is not installed must refuse to start.
	other := NewManager(t.TempDir())
	other.cat = m.cat
	err := other.Attach(context.Background(), nil, "pane1", "fake", root)
	if err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Errorf("Attach without stamp = %v, want 'not installed'", err)
	}
}

func waitPid(t *testing.T, pidFile string) int {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(pidFile); err == nil {
			var n int
			if _, err := fmt.Sscanf(string(b), "%d", &n); err == nil && n > 0 {
				return n
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("fake server never wrote its pidfile")
	return 0
}

func assertProcessGone(t *testing.T, pid int) {
	t.Helper()
	proc := filepath.Join("/proc", strconv.Itoa(pid))
	if _, err := os.Stat(proc); err != nil {
		return // already gone
	}
	// SIGKILL is asynchronous; give the reap a moment before failing.
	time.Sleep(200 * time.Millisecond)
	if _, err := os.Stat(proc); err == nil {
		t.Fatalf("process %d still alive", pid)
	}
}
