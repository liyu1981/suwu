//go:build !windows

package pty

import (
	"errors"
	"syscall"
)

// RepaintSignal is the signal the session layer sends to ask the foreground
// app to repaint at the current size without changing the PTY grid. On Unix
// that is SIGWINCH; on Windows the token is unused because SignalForeground
// is a no-op there (docs/NATIVE_WINDOWS_SUPPORT_PLAN.md §3.2) — the constant
// itself does not exist in the Windows syscall package, which is why the
// call site goes through this variable instead of naming SIGWINCH directly.
var RepaintSignal = syscall.SIGWINCH

// SignalForeground sends sig to the foreground process group of the shell's
// controlling terminal. Sending SIGWINCH this way asks whatever app currently
// owns the screen (a full-screen TUI, or the shell's readline) to repaint at
// its current size — without changing the PTY grid. This is what lets the
// browser rebuild its screen after a client-side terminal reset, where the
// server-side app otherwise has no reason to redraw.
func (s *Session) SignalForeground(sig syscall.Signal) error {
	if s.cmd == nil || s.cmd.Process == nil {
		return errors.New("pty: session not started")
	}
	pid := s.cmd.Process.Pid
	pgid := foregroundPgid(pid)
	if pgid == 0 {
		// Fall back to the shell's own process group; the shell is a session
		// leader here, so its pgid equals its pid.
		pgid = pid
	}
	// Negative pid targets the whole process group.
	return syscall.Kill(-pgid, sig)
}
