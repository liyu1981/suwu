package main

import (
	"fmt"
	"os"
	"path/filepath"

	"suwu/pkg/suwudir"
)

// daemon executes the embedded daemon manager for the given subcommand
// (start, stop, restart, status, logs). Environment variables (SUWU_BIN,
// SUWU_VAR) are set so the manager uses the correct binary and data paths.
//
// When a background service (systemd user service, launchd agent, Task
// Scheduler task) is installed, the standard subcommands are redirected to
// the service manager so the service gets its lifecycle management.
//
// The embedded manager itself is platform-specific (runEmbeddedDaemon):
// the serve_suwu.sh script via bash on Unix, a Go implementation on
// Windows where there is no bash (docs/NATIVE_WINDOWS_SUPPORT_PLAN.md
// §3.6/§6.2).
func daemon(args []string) error {
	// ── Service redirect ─────────────────────────────────────────────
	// If a service is installed, delegate to the service manager for the
	// standard subcommands. This gives the service crash recovery and
	// lifecycle management where the platform provides it.
	if handled, err := userServiceRedirect(args); handled {
		return err
	}

	// ── Embedded manager fallback ────────────────────────────────────
	// When no service is in use, the embedded daemon manager handles
	// start/stop/restart/status/logs.
	bin, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable: %w", err)
	}
	bin, err = filepath.EvalSymlinks(bin)
	if err != nil {
		return fmt.Errorf("resolve symlinks: %w", err)
	}

	// Let the manager find the binary that is currently running.
	if os.Getenv("SUWU_BIN") == "" {
		os.Setenv("SUWU_BIN", bin)
	}
	// Data dir for config, certs, logs and PID (default ~/.suwu, override
	// with SUWU_VAR).
	dataDir, err := suwudir.DataDir()
	if err != nil {
		return fmt.Errorf("resolve data directory: %w", err)
	}
	if os.Getenv("SUWU_VAR") == "" {
		os.Setenv("SUWU_VAR", dataDir)
	}

	return runEmbeddedDaemon(args)
}
