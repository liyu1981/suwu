//go:build darwin

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"text/template"

	"suwu/pkg/suwudir"
)

const launchdLabel = "com.suwu.suwu"

func hasLaunchctl() bool {
	_, err := exec.LookPath("launchctl")
	return err == nil
}

func launchdPaths() (plist string, err error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist"), nil
}

func hasLaunchdUserService() bool {
	plist, err := launchdPaths()
	if err != nil {
		return false
	}
	_, err = os.Stat(plist)
	return err == nil
}

func renderLaunchdPlist(bin, dataDir string) (string, error) {
	tmpl := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>{{.Label}}</string>
  <key>ProgramArguments</key>
  <array>
    <string>{{.Bin}}</string>
    <string>serve</string>
  </array>
  <key>WorkingDirectory</key>
  <string>{{.Dir}}</string>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>StandardOutPath</key>
  <string>{{.Dir}}/suwu.log</string>
  <key>StandardErrorPath</key>
  <string>{{.Dir}}/suwu.log</string>
  <key>EnvironmentVariables</key>
  <dict>
    <key>SUWU_BIN</key>
    <string>{{.Bin}}</string>
    <key>SUWU_VAR</key>
    <string>{{.Dir}}</string>
  </dict>
</dict>
</plist>
`
	t, err := template.New("plist").Parse(tmpl)
	if err != nil {
		return "", err
	}
	var buf strings.Builder
	data := struct {
		Label string
		Bin   string
		Dir   string
	}{launchdLabel, bin, dataDir}
	if err := t.Execute(&buf, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func installLaunchdService() error {
	if !hasLaunchctl() {
		return fmt.Errorf("launchctl not found")
	}
	bin, dataDir, err := servicePathsDarwin()
	if err != nil {
		return err
	}
	plist, err := launchdPaths()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(plist), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	content, err := renderLaunchdPlist(bin, dataDir)
	if err != nil {
		return err
	}
	if err := os.WriteFile(plist, []byte(content), 0o644); err != nil {
		return err
	}
	fmt.Printf("  ✅ wrote %s\n", plist)
	uid := os.Getuid()
	domain := fmt.Sprintf("gui/%d", uid)
	// Best-effort bootout of any previous instance.
	_ = exec.Command("launchctl", "bootout", domain+"/"+launchdLabel).Run()
	if out, err := exec.Command("launchctl", "bootstrap", domain, plist).CombinedOutput(); err != nil {
		return fmt.Errorf("launchctl bootstrap: %s (%w)", strings.TrimSpace(string(out)), err)
	}
	_ = exec.Command("launchctl", "enable", domain+"/"+launchdLabel).Run()
	fmt.Println("  ✅ enabled launchd agent")
	return nil
}

func uninstallLaunchdService() error {
	plist, err := launchdPaths()
	if err != nil {
		return err
	}
	uid := os.Getuid()
	domain := fmt.Sprintf("gui/%d", uid)
	_ = exec.Command("launchctl", "bootout", domain+"/"+launchdLabel).Run()
	if err := os.Remove(plist); err != nil && !os.IsNotExist(err) {
		return err
	}
	fmt.Printf("  ✅ removed %s\n", plist)
	return nil
}

func startLaunchdService() error {
	uid := os.Getuid()
	domain := fmt.Sprintf("gui/%d", uid)
	out, err := exec.Command("launchctl", "kickstart", "-k", domain+"/"+launchdLabel).CombinedOutput()
	if err != nil {
		return fmt.Errorf("launchctl kickstart: %s (%w)", strings.TrimSpace(string(out)), err)
	}
	return nil
}

func stopLaunchdService() error {
	uid := os.Getuid()
	domain := fmt.Sprintf("gui/%d", uid)
	out, err := exec.Command("launchctl", "kill", "SIGTERM", domain+"/"+launchdLabel).CombinedOutput()
	if err != nil {
		return fmt.Errorf("launchctl kill: %s (%w)", strings.TrimSpace(string(out)), err)
	}
	return nil
}

func restartLaunchdService() error {
	if err := stopLaunchdService(); err != nil {
		// ignore
	}
	return startLaunchdService()
}

func statusLaunchdService() error {
	uid := os.Getuid()
	domain := fmt.Sprintf("gui/%d", uid)
	cmd := exec.Command("launchctl", "print", domain+"/"+launchdLabel)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func logsLaunchdService() error {
	home, _ := os.UserHomeDir()
	logPath := filepath.Join(home, ".suwu", "suwu.log")
	cmd := exec.Command("tail", "-f", logPath)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// servicePathsDarwin returns canonical paths (no systemd service file).
func servicePathsDarwin() (bin, dataDir string, err error) {
	binPath, err := os.Executable()
	if err != nil {
		return "", "", err
	}
	binPath, err = filepath.EvalSymlinks(binPath)
	if err != nil {
		return "", "", err
	}
	dataDir, err = suwudir.DataDir()
	if err != nil {
		return "", "", err
	}
	return binPath, dataDir, nil
}

func hasUserService() bool        { return hasLaunchctl() }
func installUserService() error   { return installLaunchdService() }
func uninstallUserService() error { return uninstallLaunchdService() }
func startUserService() error     { return startLaunchdService() }

// ── Cross-platform service hooks (docs/NATIVE_WINDOWS_SUPPORT_PLAN.md §3.21) ──

// hasUserServiceBackend reports whether the service backend is available at
// all (launchctl in PATH). Onboarding gates its service prompts on this.
func hasUserServiceBackend() bool { return hasLaunchctl() }

// userServiceInstalled reports whether the launchd agent is installed.
func userServiceInstalled() bool { return hasLaunchdUserService() }

// userServiceNoun names the backend for user-facing text.
func userServiceNoun() string { return "launchd user agent" }

// userServicePrompt returns the install/refresh prompt title and description.
func userServicePrompt(refresh bool) (string, string) {
	if refresh {
		return "Refresh the existing launchd user agent?",
			"Rewrites the plist from the current settings."
	}
	return "Install a launchd user agent?",
		"Suwu can restart automatically and start on login."
}

// userServiceActive reports whether the service is running. launchctl print
// succeeds when the task is loaded; with KeepAlive=true launchd keeps it
// running, so "loaded" is the honest activity check for onboarding verify.
// A stricter parse would depend on the exact `state =` line format, which
// varies across macOS versions.
func userServiceActive() error {
	uid := os.Getuid()
	out, err := exec.Command("launchctl", "print", fmt.Sprintf("gui/%d/%s", uid, launchdLabel)).CombinedOutput()
	if err != nil {
		return fmt.Errorf("launchctl print: %s (%w)", strings.TrimSpace(string(out)), err)
	}
	return nil
}

func userServiceRedirect(args []string) (bool, error) {
	if !hasLaunchdUserService() || len(args) == 0 {
		return false, nil
	}
	switch args[0] {
	case "start":
		return true, startLaunchdService()
	case "stop":
		return true, stopLaunchdService()
	case "restart":
		return true, restartLaunchdService()
	case "status":
		return true, statusLaunchdService()
	case "logs":
		return true, logsLaunchdService()
	case "install":
		fmt.Println("launchd service already installed")
		return true, nil
	case "uninstall":
		return true, uninstallLaunchdService()
	}
	return false, nil
}
