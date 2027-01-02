// Package pty wraps creating and managing a shell pseudo-terminal session.
package pty

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"

	"github.com/charmbracelet/x/xpty"
)

// ptm is the master side of the session's pseudo-terminal. The concrete
// backend is platform-specific (backend_unix.go / backend_windows.go):
// creack/pty's master on Unix, an xpty ConPTY on Windows.
type ptm interface {
	Read(p []byte) (int, error)
	Write(p []byte) (int, error)
	Resize(cols, rows uint16) error
	Close() error
}

// Session is a single shell PTY session.
type Session struct {
	cmd *exec.Cmd
	ptm ptm
}

// StartWithCWD launches the user's shell in a new PTY with the given size
// and an optional initial working directory. If cwd is empty, the home
// directory is used.
//
// The shell is resolved per platform (resolveShell): $SHELL on Unix,
// PowerShell 7 (pwsh) on Windows — the only supported Windows shell, with
// no powershell.exe/cmd.exe fallback and no WSL shells (decision 2027-01-02,
// docs/NATIVE_WINDOWS_SUPPORT_PLAN.md §3.3). A missing pwsh is an
// actionable error, not a silent degradation.
func StartWithCWD(cols, rows uint16, cwd string) (*Session, error) {
	shell, err := resolveShell()
	if err != nil {
		return nil, err
	}

	dir := cwd
	if dir == "" {
		home, err := homeDir()
		if err != nil {
			return nil, err
		}
		dir = home
	}

	cmd := exec.Command(shell)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"TERM=xterm-256color",
		"COLORTERM=truecolor",
		"COLORFGBG=15;0",
	)

	p, err := startPtm(cmd, cols, rows)
	if err != nil {
		return nil, err
	}

	return &Session{cmd: cmd, ptm: p}, nil
}

// Read implements io.Reader over the PTY master.
func (s *Session) Read(p []byte) (int, error) {
	return s.ptm.Read(p)
}

// Write implements io.Writer over the PTY master.
func (s *Session) Write(p []byte) (int, error) {
	return s.ptm.Write(p)
}

// Resize updates the PTY window size.
func (s *Session) Resize(cols, rows uint16) error {
	return s.ptm.Resize(cols, rows)
}

// Kill terminates the session and its shell.
func (s *Session) Kill() error {
	if s.ptm != nil {
		_ = s.ptm.Close()
	}
	if s.cmd != nil && s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
	}
	return nil
}

// Wait blocks until the shell exits and returns its exit code.
// Returns -1 if no process info is available.
func (s *Session) Wait() int {
	if s.cmd == nil || s.cmd.Process == nil {
		return -1
	}
	// xpty.WaitProcess works around golang/go#62710: cmd.Wait is broken
	// against ConPTY processes, so on Windows it waits on the process handle
	// directly (and falls back to cmd.Wait elsewhere). Note that
	// os.Process.Wait reports a non-zero exit with a *nil* error on Windows,
	// so the exit code must come from the process state, not from the error
	// type alone.
	err := xpty.WaitProcess(context.Background(), s.cmd)
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode()
		}
		return -1
	}
	if s.cmd.ProcessState != nil {
		return s.cmd.ProcessState.ExitCode()
	}
	return 0
}

// Pid returns the shell process ID, or -1 if unavailable.
func (s *Session) Pid() int {
	if s.cmd == nil || s.cmd.Process == nil {
		return -1
	}
	return s.cmd.Process.Pid
}

func homeDir() (string, error) {
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		return h, nil
	}
	u, err := user.Current()
	if err != nil {
		return "", err
	}
	if u.HomeDir == "" {
		return "", errors.New("could not determine home directory")
	}
	return filepath.Clean(u.HomeDir), nil
}

// Home returns the user's home directory.
func Home() (string, error) {
	return homeDir()
}
