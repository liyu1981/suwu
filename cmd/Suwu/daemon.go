package main

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"suwu/pkg/suwudir"
)

//go:embed serve_suwu.sh
var serveScript string

// daemon executes the embedded serve_suwu.sh via bash -s, forwarding the
// given subcommand (start, stop, restart, status, logs). Environment
// variables (SUWU_BIN, SUWU_VAR) are set so the script manages the correct
// binary and data paths.
//
// When a systemd user service is installed, the standard subcommands
// (start, stop, restart, status, logs) are redirected to systemctl/journalctl
// so the service gets systemd's crash recovery and lifecycle management.
func daemon(args []string) error {
	// ── Systemd redirect ─────────────────────────────────────────────
	// If the systemd service file is installed, delegate to systemctl
	// for the standard subcommands. This gives the service auto-restart
	// on crash, clean stop semantics, and journal-based logs.
	if handled, err := userServiceRedirect(args); handled {
		return err
	}

	// ── Embedded bash-script fallback ────────────────────────────────
	// When systemd is not in use, the original shell-script daemon
	// manager handles start/stop/restart/status/logs.
	bin, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable: %w", err)
	}
	bin, err = filepath.EvalSymlinks(bin)
	if err != nil {
		return fmt.Errorf("resolve symlinks: %w", err)
	}

	// Let the script find the binary that is currently running.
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

	cmd := exec.Command("bash", "-s")
	cmd.Args = append([]string{"bash", "-s"}, args...)
	cmd.Stdin = strings.NewReader(serveScript)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			os.Exit(exitErr.ExitCode())
		}
		return err
	}
	return nil
}
