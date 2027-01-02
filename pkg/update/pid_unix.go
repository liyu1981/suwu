//go:build !windows

package update

import (
	"os/exec"
	"strconv"
	"time"
)

// pidAlive reports whether the daemon process group is alive. The daemon is
// started with setsid, so the PID in the file is a process-group leader;
// kill -0 -pid checks the group without sending a signal.
func pidAlive(pid int) bool {
	return exec.Command("kill", "-0", "-"+strconv.Itoa(pid)).Run() == nil
}

// stopPID stops the daemon process group: SIGINT for a graceful drain, then
// SIGTERM, then SIGKILL, waiting daemonStopTimeout in total.
func stopPID(pid int) {
	// Graceful: SIGINT — the server prints "Shutting down..." and drains.
	_ = exec.Command("kill", "-INT", "-"+strconv.Itoa(pid)).Run()

	deadline := time.Now().Add(daemonStopTimeout)
	for time.Now().Before(deadline) {
		if !pidAlive(pid) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}

	// Force: SIGTERM.
	_ = exec.Command("kill", "-TERM", "-"+strconv.Itoa(pid)).Run()
	time.Sleep(500 * time.Millisecond)

	// Last resort: SIGKILL.
	_ = exec.Command("kill", "-9", "-"+strconv.Itoa(pid)).Run()
	time.Sleep(200 * time.Millisecond)
}
