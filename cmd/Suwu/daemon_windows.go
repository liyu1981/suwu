//go:build windows

package main

// The Go daemon manager for Windows — a twin of serve_suwu.sh (the Unix
// embedded manager), because there is no bash on Windows
// (docs/NATIVE_WINDOWS_SUPPORT_PLAN.md §3.6/§6.2). Same subcommands
// (start|stop|restart|status|logs), same PID/log conventions under the data
// dir, same env-resolution precedence (shell env → suwu.env → defaults).
//
// Differences from the Unix script, all deliberate:
//   - The server is spawned detached (CREATE_NO_WINDOW | DETACHED_PROCESS)
//     with its stdio appended to suwu.log. It survives terminal close but
//     not logoff/reboot — the Task Scheduler task from `suwu service-install`
//     restarts it at logon.
//   - Stop is TerminateProcess, not a signal cascade: a detached process has
//     no console, so SIGINT/SIGTERM cannot be delivered to it (§3.7).
//   - Stray-process reaping (pgrep/pkill -f) is skipped: there is no cheap
//     way to tell `suwu.exe serve` from other suwu invocations without WMI,
//     and reaping all suwu.exe processes would kill the CLI itself. The PID
//     file is authoritative; a stray can only survive a crashed run that
//     also lost its PID file.

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"suwu/pkg/envfile"
	"suwu/pkg/suwudir"

	"golang.org/x/sys/windows"
)

const (
	defaultMaxLogBytes = 5 << 20 // 5 MiB, mirrors serve_suwu.sh
	logTailPoll        = 200 * time.Millisecond
	stillActive        = 259 // STILL_ACTIVE exit code
)

func runEmbeddedDaemon(args []string) error {
	cmd := "start"
	if len(args) > 0 {
		cmd = args[0]
	}
	switch cmd {
	case "start":
		return daemonStart()
	case "stop":
		return daemonStop()
	case "restart":
		if err := daemonStop(); err != nil {
			return err
		}
		return daemonStart()
	case "status":
		return daemonStatus()
	case "logs":
		return daemonLogs()
	default:
		return fmt.Errorf("usage: suwu daemon {start|stop|restart|status|logs}")
	}
}

// daemonPaths returns the log and PID file paths under the data directory.
func daemonPaths() (logPath, pidPath string, err error) {
	dir, err := suwudir.DataDir()
	if err != nil {
		return "", "", err
	}
	return filepath.Join(dir, "suwu.log"), filepath.Join(dir, "suwu.pid"), nil
}

// ── Config resolution (serve_suwu.sh precedence chain) ────────────────

// serviceEnv is the resolved server configuration the daemon reports and
// hands to the child: shell env beats suwu.env beats defaults.
type serviceEnv struct {
	host      string
	mode      string
	httpsPort string
	httpPort  string
	certFile  string
	keyFile   string
}

// resolveServiceEnv resolves the server configuration with the same
// precedence serve_suwu.sh mirrors: shell env beats suwu.env beats defaults.
// envfile.Load provides exactly that precedence (keys already in the
// environment win), and the resolved values are set into the process
// environment so the detached child inherits them.
func resolveServiceEnv(dataDir string) (serviceEnv, error) {
	if err := envfile.Load(filepath.Join(dataDir, "suwu.env")); err != nil {
		return serviceEnv{}, err
	}
	setDefault := func(key, def string) {
		if os.Getenv(key) == "" {
			_ = os.Setenv(key, def)
		}
	}
	setDefault("HOST", "127.0.0.1")
	setDefault("SERVER_MODE", "https")
	setDefault("HTTPS_PORT", "8181")
	setDefault("HTTP_PORT", "8180")
	// TLS files are passed through when configured; otherwise the generated
	// pair in the data dir is used, like the script.
	if os.Getenv("TLS_CERT_FILE") == "" && os.Getenv("TLS_KEY_FILE") == "" {
		cert := filepath.Join(dataDir, "cert", "tls-cert.pem")
		key := filepath.Join(dataDir, "cert", "tls-key.pem")
		if fileExists(cert) && fileExists(key) {
			_ = os.Setenv("TLS_CERT_FILE", cert)
			_ = os.Setenv("TLS_KEY_FILE", key)
		}
	}
	e := serviceEnv{
		host:      os.Getenv("HOST"),
		mode:      os.Getenv("SERVER_MODE"),
		httpsPort: os.Getenv("HTTPS_PORT"),
		httpPort:  os.Getenv("HTTP_PORT"),
		certFile:  os.Getenv("TLS_CERT_FILE"),
		keyFile:   os.Getenv("TLS_KEY_FILE"),
	}
	switch e.mode {
	case "https", "http", "https+http":
	default:
		return e, fmt.Errorf("invalid SERVER_MODE=%s (use https, http, or https+http)", e.mode)
	}
	return e, nil
}

// serviceURL renders the server URL the way serve_suwu.sh does: wildcard
// binds are reachable via loopback, so show a clickable URL and note the
// actual bind address. HOST=auto resolves to the real hostname.
func serviceURL(e serviceEnv) string {
	displayHost := e.host
	bindNote := ""
	switch e.host {
	case "auto":
		bindNote = " (bound to 0.0.0.0)"
		if h, err := os.Hostname(); err == nil && h != "" {
			displayHost = h
		} else {
			displayHost = "127.0.0.1"
		}
	case "0.0.0.0", "::", "*", "":
		if e.host != "" {
			bindNote = " (bound to " + e.host + ")"
		}
		displayHost = "127.0.0.1"
	}
	urlFor := func(scheme, port string) string {
		return fmt.Sprintf("%s://%s:%s%s", scheme, displayHost, port, bindNote)
	}
	switch e.mode {
	case "https":
		return urlFor("https", e.httpsPort)
	case "http":
		return urlFor("http", e.httpPort)
	default: // https+http
		return urlFor("https", e.httpsPort) + " and " + urlFor("http", e.httpPort)
	}
}

// ── Process management ────────────────────────────────────────────────

// daemonAlive reports whether pid is still running.
func daemonAlive(pid int) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == stillActive
}

// daemonPID reads the PID file; returns 0 when absent or unreadable.
func daemonPID(pidPath string) int {
	data, err := os.ReadFile(pidPath)
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return 0
	}
	return pid
}

// rotateLog mirrors the script's rotate: over MAX_LOG_BYTES (default 5 MiB),
// shift suwu.log.1 → suwu.log.2, then suwu.log → suwu.log.1. Windows rename
// fails when the destination exists, so the old generation is removed first;
// a sharing violation (crashed server still holding the log) is tolerated
// with a warning rather than failing the start.
func rotateLog(logPath string) {
	maxBytes := defaultMaxLogBytes
	if v := os.Getenv("MAX_LOG_BYTES"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			maxBytes = n
		}
	}
	info, err := os.Stat(logPath)
	if err != nil || info.Size() < int64(maxBytes) {
		return
	}
	if _, err := os.Stat(logPath + ".1"); err == nil {
		_ = os.Remove(logPath + ".2")
		if err := os.Rename(logPath+".1", logPath+".2"); err != nil {
			fmt.Fprintf(os.Stderr, "warning: could not rotate %s.1: %v\n", logPath, err)
			return
		}
	}
	if err := os.Rename(logPath, logPath+".1"); err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not rotate %s: %v\n", logPath, err)
		return
	}
	fmt.Printf("rotated %s -> %s.1\n", logPath, logPath)
}

func daemonStart() error {
	// SUWU_BIN/SUWU_VAR are set by daemon() before this runs.
	bin := os.Getenv("SUWU_BIN")
	if bin == "" {
		return fmt.Errorf("SUWU_BIN is not set")
	}
	if _, err := os.Stat(bin); err != nil {
		return fmt.Errorf("suwu binary not found at %s", bin)
	}
	dataDir, err := suwudir.DataDir()
	if err != nil {
		return fmt.Errorf("resolve data directory: %w", err)
	}
	logPath, pidPath, err := daemonPaths()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return fmt.Errorf("create data directory %s: %w", dataDir, err)
	}

	if pid := daemonPID(pidPath); pid > 0 && daemonAlive(pid) {
		fmt.Printf("already running (pid %d)\n", pid)
		return nil
	}
	rotateLog(logPath)

	env, err := resolveServiceEnv(dataDir)
	if err != nil {
		return err
	}
	// resolveServiceEnv has set HOST/SERVER_MODE/ports/TLS into the process
	// environment (shell env winning over suwu.env over defaults), so the
	// child inherits the resolved configuration through os.Environ().
	childEnv := os.Environ()

	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("open log %s: %w", logPath, err)
	}
	defer logFile.Close() // the child keeps its own inherited handle

	cmd := exec.Command(bin, "serve")
	cmd.Env = childEnv
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NO_WINDOW | windows.DETACHED_PROCESS,
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start server: %w", err)
	}
	if err := os.WriteFile(pidPath, []byte(strconv.Itoa(cmd.Process.Pid)), 0o644); err != nil {
		return fmt.Errorf("write pid file: %w", err)
	}
	fmt.Printf("started (pid %d) -> %s\n", cmd.Process.Pid, serviceURL(env))
	fmt.Printf("log: %s\n", logPath)
	return nil
}

func daemonStop() error {
	_, pidPath, err := daemonPaths()
	if err != nil {
		return err
	}
	pid := daemonPID(pidPath)
	if pid <= 0 || !daemonAlive(pid) {
		fmt.Println("not running")
		return nil
	}
	// TerminateProcess: no graceful drain is possible for a detached process
	// (no console → no signals, §3.7). The wait mirrors the script's 3s grace
	// window.
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if !daemonAlive(pid) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = os.Remove(pidPath)
	fmt.Println("stopped")
	return nil
}

func daemonStatus() error {
	logPath, pidPath, err := daemonPaths()
	if err != nil {
		return err
	}
	pid := daemonPID(pidPath)
	if pid > 0 && daemonAlive(pid) {
		if dataDir, err := suwudir.DataDir(); err == nil {
			if env, err := resolveServiceEnv(dataDir); err == nil {
				fmt.Printf("Suwu server: running (pid %d) -> %s\n", pid, serviceURL(env))
				fmt.Printf("log: %s\n", logPath)
				return nil
			}
		}
		fmt.Printf("Suwu server: running (pid %d)\n", pid)
		fmt.Printf("log: %s\n", logPath)
		return nil
	}
	fmt.Println("Suwu server: not running")
	return nil
}

// daemonLogs tails the server log: prints the last 10 lines, then follows —
// the Go twin of `tail -f`. Ctrl+C exits.
func daemonLogs() error {
	logPath, _, err := daemonPaths()
	if err != nil {
		return err
	}
	f, err := os.Open(logPath)
	if err != nil {
		return fmt.Errorf("open log %s: %w (has the server been started?)", logPath, err)
	}
	defer f.Close()

	// Print the tail: read at most the last 64 KiB, drop the partial first
	// line, keep the last 10 lines.
	const tailBytes = 64 << 10
	const tailLines = 10
	info, err := f.Stat()
	if err != nil {
		return err
	}
	start := int64(0)
	if info.Size() > tailBytes {
		start = info.Size() - tailBytes
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return err
	}
	if start > 0 {
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			data = data[i+1:]
		}
	}
	trimmed := strings.TrimRight(string(data), "\n")
	if trimmed != "" {
		lines := strings.Split(trimmed, "\n")
		if len(lines) > tailLines {
			lines = lines[len(lines)-tailLines:]
		}
		for _, l := range lines {
			fmt.Println(l)
		}
	}

	// Follow: poll for growth, handle truncation/rotation by starting over.
	offset := info.Size()
	if start > 0 {
		offset, _ = f.Seek(0, io.SeekEnd)
	}
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt)
	defer signal.Stop(sigCh)
	ticker := time.NewTicker(logTailPoll)
	defer ticker.Stop()
	buf := make([]byte, 4096)
	for {
		select {
		case <-sigCh:
			return nil
		case <-ticker.C:
			info, err := f.Stat()
			if err != nil {
				return err
			}
			if info.Size() < offset {
				offset = 0
				if _, err := f.Seek(0, io.SeekStart); err != nil {
					return err
				}
			}
			n, err := f.Read(buf)
			if n > 0 {
				os.Stdout.Write(buf[:n])
				offset += int64(n)
			}
			if err != nil && err != io.EOF {
				return err
			}
		}
	}
}
