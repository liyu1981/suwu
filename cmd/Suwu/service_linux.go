//go:build linux

package main

import (
	"fmt"
)

// hasUserService reports whether a background service manager is available.
// Note the "installed" semantics (the unit file exists) — onboarding gates
// its install step on hasUserServiceBackend instead, and fresh-machine
// installs go through `suwu service-install`.
func hasUserService() bool { return hasSystemdUserService() }

// installUserService installs the background service.
func installUserService() error { return installSystemdService() }

// startUserService starts the background service.
func startUserService() error { return systemctlUser("start", "suwu") }

// ── Cross-platform service hooks (docs/NATIVE_WINDOWS_SUPPORT_PLAN.md §3.21) ──

// hasUserServiceBackend reports whether the service backend is available at
// all (systemctl in PATH). Onboarding gates its service prompts on this, not
// on installed-ness.
func hasUserServiceBackend() bool { return hasSystemctl() }

// userServiceInstalled reports whether the service is installed.
func userServiceInstalled() bool { return hasSystemdUserService() }

// userServiceNoun names the backend for user-facing text.
func userServiceNoun() string { return "systemd user service" }

// userServicePrompt returns the install/refresh prompt title and description.
func userServicePrompt(refresh bool) (string, string) {
	if refresh {
		return "Refresh the existing systemd user service?",
			"Rewrites the unit from the current settings; drop-ins are kept."
	}
	return "Install a systemd user service?",
		"Suwu can restart automatically and start on login."
}

// userServiceActive reports whether the service is running.
func userServiceActive() error { return systemctlUser("is-active", "--quiet", "suwu") }

// userServiceRedirect delegates daemon subcommands to the service manager when
// a service is installed. Returns handled=false to fall through to the
// embedded shell-script manager.
func userServiceRedirect(args []string) (bool, error) {
	if !hasSystemdUserService() || len(args) == 0 {
		return false, nil
	}
	switch args[0] {
	case "start", "stop", "restart", "status":
		return true, systemctlUser(args[0], "suwu")
	case "logs":
		return true, journalctlUser()
	case "install":
		fmt.Println("systemd service already installed")
		return true, nil
	case "uninstall":
		return true, uninstallSystemdService()
	}
	return false, nil
}
