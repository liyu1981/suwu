//go:build !windows

package pty

import (
	"os"
	"os/exec"

	"github.com/creack/pty"
)

// startPtm creates the pseudo-terminal for cmd at the given size and starts
// it, returning the master side.
//
// This is creack/pty's StartWithSize, which suwu's session semantics depend
// on:
//   - Setsid/Setctty: the child gets a new session and a controlling
//     terminal. Job control, foreground-process-group detection
//     (foregroundPgid) and SignalForeground all rely on it — without it the
//     child would inherit suwu's own process group.
//   - The parent keeps only the master (the slave is closed best-effort
//     right after start), so the master read sees EOF when the shell exits.
func startPtm(cmd *exec.Cmd, cols, rows uint16) (ptm, error) {
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: cols, Rows: rows})
	if err != nil {
		return nil, err
	}
	return unixPtm{f}, nil
}

type unixPtm struct{ f *os.File }

func (u unixPtm) Read(p []byte) (int, error) { return u.f.Read(p) }

func (u unixPtm) Write(p []byte) (int, error) { return u.f.Write(p) }

func (u unixPtm) Resize(cols, rows uint16) error {
	return pty.Setsize(u.f, &pty.Winsize{Cols: cols, Rows: rows})
}

func (u unixPtm) Close() error { return u.f.Close() }
