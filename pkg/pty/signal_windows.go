//go:build windows

package pty

import (
	"errors"
	"syscall"
)

// RepaintSignal is unused on Windows: there are no process groups and no
// SIGWINCH (the constant does not exist in the Windows syscall package).
// SignalForeground keeps the session-layer API compiling; the repaint
// mitigation on Windows is a same-size ConPTY resize
// (docs/NATIVE_WINDOWS_SUPPORT_PLAN.md §3.2).
var RepaintSignal syscall.Signal

// SignalForeground is a no-op on Windows. ConPTY has no process groups and
// no SIGWINCH to deliver; the repaint-after-reset mitigation is a resize to
// the same size, which wakes the console (docs/NATIVE_WINDOWS_SUPPORT_PLAN.md
// §3.2). The unstarted-session check is kept so the method's contract — and
// its tests — behave identically across platforms.
func (s *Session) SignalForeground(sig syscall.Signal) error {
	if s.cmd == nil || s.cmd.Process == nil {
		return errors.New("pty: session not started")
	}
	return nil
}
