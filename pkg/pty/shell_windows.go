//go:build windows

package pty

import (
	"errors"
	"os/exec"
)

// pwshInstallHint is the actionable guidance for the missing prerequisite.
// PowerShell 7 is the only supported Windows shell (decision 2027-01-02,
// docs/NATIVE_WINDOWS_SUPPORT_PLAN.md §3.3): no powershell.exe/cmd.exe
// fallback, no shell picker, no WSL shells. A missing pwsh is a hard stop
// with install instructions, never a silent degradation.
const pwshInstallHint = "PowerShell 7 (pwsh) was not found on PATH. " +
	"Install it with `winget install Microsoft.PowerShell`, " +
	"or download the MSI from https://github.com/PowerShell/PowerShell/releases"

// resolveShell returns pwsh — the only supported Windows shell.
func resolveShell() (string, error) {
	shell, err := exec.LookPath("pwsh")
	if err != nil {
		return "", errors.New("pty: " + pwshInstallHint)
	}
	return shell, nil
}

// ShellPath returns the shell used for sessions, for display. When pwsh is
// missing it reports that instead of pretending a shell exists.
func ShellPath() string {
	shell, err := resolveShell()
	if err != nil {
		return "pwsh not found — install PowerShell 7 (winget install Microsoft.PowerShell)"
	}
	return shell
}
