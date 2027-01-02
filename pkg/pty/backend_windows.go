//go:build windows

package pty

import (
	"os/exec"

	"github.com/charmbracelet/x/xpty"
)

// startPtm creates a ConPTY for cmd at the given size and starts it,
// returning the master side.
//
// ConPTY is the only PTY that works with the Windows console — creack/pty
// returns ErrUnsupported on Windows (its start_windows.go). xpty also owns
// the golang/go#62710 wait workaround; see Session.Wait, which routes
// through xpty.WaitProcess on every platform.
func startPtm(cmd *exec.Cmd, cols, rows uint16) (ptm, error) {
	p, err := xpty.NewPty(int(cols), int(rows))
	if err != nil {
		return nil, err
	}
	if err := p.Start(cmd); err != nil {
		_ = p.Close()
		return nil, err
	}
	return conPtm{p}, nil
}

type conPtm struct{ p xpty.Pty }

func (c conPtm) Read(p []byte) (int, error) { return c.p.Read(p) }

func (c conPtm) Write(p []byte) (int, error) { return c.p.Write(p) }

func (c conPtm) Resize(cols, rows uint16) error {
	return c.p.Resize(int(cols), int(rows))
}

func (c conPtm) Close() error { return c.p.Close() }
