//go:build windows

package main

import "fmt"

// useCmd is a stub on Windows: `suwu use` runs a command with DISPLAY=:N set
// for an X11 virtual display, and X11 does not exist on Windows
// (docs/NATIVE_WINDOWS_SUPPORT_PLAN.md §3.13/§4.6 — the one CLI command that
// is impossible there). An honest error beats a confusing DISPLAY failure.
func useCmd(args []string) error {
	return fmt.Errorf("suwu use requires X11 (virtual displays) — not available on Windows")
}
