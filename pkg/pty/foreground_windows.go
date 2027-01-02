//go:build windows

package pty

// GetSessionState is a stub on Windows, mirroring the darwin stub: there is
// no /proc, so there is no cwd or foreground-command detection
// (docs/NATIVE_WINDOWS_SUPPORT_PLAN.md §3.2). Callers degrade gracefully —
// the terminal tile shows no cwd and mouse reports are stripped at the PTY
// boundary (the documented macOS-parity behaviour). The recorded recovery
// paths are an OSC 7 prompt hook for cwd (§4.5) and a VT-mirror mouse gate
// (§4.5); both are post-v1.
func GetSessionState(shellPid int) (cwd string, foreground string) {
	return "", ""
}
