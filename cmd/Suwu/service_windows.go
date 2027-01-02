//go:build windows

package main

// Windows service backend: a per-user Task Scheduler task that starts Suwu
// at logon (docs/NATIVE_WINDOWS_SUPPORT_PLAN.md §3.6/§6.2). No admin needed,
// no real Windows service (session 0 is deferred — it would need admin and
// change the home/dir story).
//
// The task is a LOGON TRIGGER, not the lifecycle owner: its action is
// `suwu.exe daemon start` — the Go daemon manager (daemon_windows.go) — so
// the server gets the same PID-file/log lifecycle whether it was started by
// hand, by onboarding, or by the logon task. `schtasks /End` kills the
// short-lived task process, not the detached server, which is why lifecycle
// subcommands fall through to the Go daemon manager instead of being
// redirected here (§6.2 refinement).

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"suwu/pkg/suwudir"
)

// suwuTaskName is the per-user Task Scheduler task name.
const suwuTaskName = "Suwu"

// serviceBin returns the canonical path of the running binary.
func serviceBin() (string, error) {
	binPath, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(binPath)
}

// taskAction is the command the logon task runs. The inner quotes are
// required: schtasks parses the /TR value itself and the binary path may
// contain spaces.
func taskAction() (string, error) {
	bin, err := serviceBin()
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("\"%s\" daemon start", bin), nil
}

// hasSchtasks reports whether the Task Scheduler CLI is available. It ships
// with every supported Windows (10 1809+), so this is effectively always
// true — the same "backend available" semantics as hasSystemctl on Linux.
func hasSchtasks() bool {
	_, err := exec.LookPath("schtasks")
	return err == nil
}

// taskExists reports whether the Suwu logon task is registered.
func taskExists() bool {
	out, err := exec.Command("schtasks", "/Query", "/TN", suwuTaskName, "/FO", "CSV", "/NH").CombinedOutput()
	return err == nil && len(strings.TrimSpace(string(out))) > 0
}

// ── Cross-platform service hooks ───────────────────────────────────────
//
// hasUserService follows the "backend available" semantics here (schtasks
// always exists on supported Windows), NOT the "installed" semantics of
// service_linux.go: onboarding gates its install step on hasUserService(),
// and a fresh machine has no task yet. Installed-ness is
// userServiceInstalled.

func hasUserService() bool       { return hasSchtasks() }
func userServiceInstalled() bool { return taskExists() }
func userServiceNoun() string    { return "Task Scheduler task" }

// hasUserServiceBackend reports whether the service backend is available at
// all — schtasks ships with every supported Windows (10 1809+).
func hasUserServiceBackend() bool { return hasSchtasks() }

// userServicePrompt returns the install/refresh prompt title and description.
// The capability description is honest about what the task does: start at
// logon — NOT restart on crash (that needs a real Windows service, deferred).
func userServicePrompt(refresh bool) (string, string) {
	if refresh {
		return "Refresh the existing Task Scheduler task?",
			"Re-registers the task from the current settings."
	}
	return "Install a Task Scheduler task?",
		"Suwu can start automatically when you log in."
}

// userServiceActive reports whether the Suwu server is running. The task
// action (`daemon start`) spawns the server detached and exits, so the task's
// own status flips back to "Ready" almost immediately — the honest activity
// check is the server's PID file (what `suwu daemon status` reports). Poll
// briefly: the task engine may take a moment to run the action after
// `schtasks /Run`.
func userServiceActive() error {
	_, pidPath, err := daemonPaths()
	if err != nil {
		return err
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if pid := daemonPID(pidPath); pid > 0 && daemonAlive(pid) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("suwu server is not running (no live PID in %s)", pidPath)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func installUserService() error {
	if !hasSchtasks() {
		return fmt.Errorf("schtasks not found — Task Scheduler is required on Windows")
	}
	action, err := taskAction()
	if err != nil {
		return err
	}
	dataDir, err := suwudir.DataDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	// /RL LIMITED: no elevation. /SC ONLOGON without /RU: runs only for the
	// current user at their logon. /F: overwrite an existing task (refresh).
	args := []string{"/Create", "/TN", suwuTaskName, "/SC", "ONLOGON", "/RL", "LIMITED", "/TR", action, "/F"}
	if out, err := exec.Command("schtasks", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("schtasks create: %s (%w)", strings.TrimSpace(string(out)), err)
	}
	fmt.Printf("  ✅ registered %s task (starts at logon)\n", suwuTaskName)
	fmt.Println("     start it now with: suwu daemon start")
	return nil
}

func uninstallTask() error {
	// Best-effort stop of the task process. The detached server (if any) is
	// NOT reached by /End — it is stopped separately with `suwu daemon stop`.
	_ = exec.Command("schtasks", "/End", "/TN", suwuTaskName).Run()
	if out, err := exec.Command("schtasks", "/Delete", "/TN", suwuTaskName, "/F").CombinedOutput(); err != nil {
		return fmt.Errorf("schtasks delete: %s (%w)", strings.TrimSpace(string(out)), err)
	}
	fmt.Printf("  ✅ removed %s task\n", suwuTaskName)
	if _, pidPath, err := daemonPaths(); err == nil {
		if pid := daemonPID(pidPath); pid > 0 && daemonAlive(pid) {
			fmt.Println("     note: the server is still running — stop it with 'suwu daemon stop'")
		}
	}
	return nil
}

func startUserService() error {
	out, err := exec.Command("schtasks", "/Run", "/TN", suwuTaskName).CombinedOutput()
	if err != nil {
		return fmt.Errorf("schtasks run: %s (%w)", strings.TrimSpace(string(out)), err)
	}
	return nil
}

// userServiceRedirect handles install/uninstall when the task exists.
// Lifecycle subcommands (start/stop/restart/status/logs) deliberately fall
// through (handled=false) to the Go daemon manager: the task is a logon
// trigger, not the lifecycle owner.
func userServiceRedirect(args []string) (bool, error) {
	if !taskExists() || len(args) == 0 {
		return false, nil
	}
	switch args[0] {
	case "install":
		fmt.Println("Task Scheduler task already installed")
		return true, nil
	case "uninstall":
		return true, uninstallTask()
	}
	return false, nil
}
