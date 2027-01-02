//go:build !windows

package main

import (
	_ "embed"
	"errors"
	"os"
	"os/exec"
	"strings"
)

//go:embed serve_suwu.sh
var serveScript string

// runEmbeddedDaemon executes the embedded serve_suwu.sh via bash -s,
// forwarding the given subcommand (start, stop, restart, status, logs).
func runEmbeddedDaemon(args []string) error {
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
