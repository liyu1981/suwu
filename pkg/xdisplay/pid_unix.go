//go:build !windows

package xdisplay

import "syscall"

// pidAlive reports whether pid exists. kill(pid, 0) checks existence without
// sending a signal.
func pidAlive(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}
