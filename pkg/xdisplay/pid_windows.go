//go:build windows

package xdisplay

// pidAlive is always false on Windows: X11 does not exist there, so no X
// server process can be alive (docs/NATIVE_WINDOWS_SUPPORT_PLAN.md §3.13).
// The lock-file probe in probeDisplay never finds anything on Windows anyway;
// this keeps the package compiling for the serve-shutdown paths that call
// into it.
func pidAlive(pid int) bool {
	return false
}
