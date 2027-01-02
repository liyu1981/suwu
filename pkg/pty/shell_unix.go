//go:build !windows

package pty

import "os"

// resolveShell returns the shell new sessions run: $SHELL, falling back to
// /bin/bash.
func resolveShell() (string, error) {
	if shell := os.Getenv("SHELL"); shell != "" {
		return shell, nil
	}
	return "/bin/bash", nil
}

// ShellPath returns the shell used for sessions.
func ShellPath() string {
	if shell := os.Getenv("SHELL"); shell != "" {
		return shell
	}
	return "/bin/bash"
}
