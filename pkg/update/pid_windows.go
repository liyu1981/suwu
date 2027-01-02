//go:build windows

package update

import (
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// stillActive is the exit code GetExitCodeProcess returns while the process
// is running.
const stillActive = 259

// pidAlive reports whether pid is still running. OpenProcess with
// PROCESS_QUERY_LIMITED_INFORMATION works without elevation for same-user
// processes; a failed open (invalid or foreign PID) means "not alive".
func pidAlive(pid int) bool {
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

// stopPID terminates the daemon. A detached suwu.exe serve has no console, so
// no signal can be delivered to it (GenerateConsoleCtrlEvent needs a shared
// console) — TerminateProcess is the only stop path
// (docs/NATIVE_WINDOWS_SUPPORT_PLAN.md §3.6/§3.7).
func stopPID(pid int) {
	p, err := os.FindProcess(pid)
	if err != nil {
		return
	}
	_ = p.Kill() // TerminateProcess
	deadline := time.Now().Add(daemonStopTimeout)
	for time.Now().Before(deadline) {
		if !pidAlive(pid) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}
