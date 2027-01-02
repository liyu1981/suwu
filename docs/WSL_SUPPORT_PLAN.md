# Running Suwu inside WSL — Feature Plan

> **Status:** planned, not started.
> **Revision 2 (2027-01-02):** re-researched against the codebase ~500 commits
> after revision 1. Every gap below was re-verified against current code; two
> new gaps were found (§3.3); the design was rewritten around the service
> abstraction, sectioned onboarding wizard, and `~/.suwu` root that landed in
> the meantime (§4.3, §4.6); a native-Windows assessment was added (§10).
> **Goal:** `suwu` installs, onboards, runs in the background, and is reachable
> from the *Windows* browser with no WSL-specific guesswork — whether the
> distro boots systemd or not.

Companion docs: `docs/INSTALL_PLAN.md` (install/onboard plumbing),
`docs/MACOS_SUPPORT_PLAN.md` (shares `pkg/platform` and the `OpenBrowser`
helper; its §4.2 explicitly defers that package to this plan),
`docs/DB_BROWSER_PLAN.md` (plan format).

Owner area: new `pkg/platform/`, `cmd/Suwu/{main,onboard,systemd,daemon,
service_linux}.go`, new `cmd/Suwu/wsl.go`, `cmd/Suwu/serve_suwu.sh`,
`serve-dev.sh`, `install.sh`, `website/docs/pages/get-started.content.html`.

**What changed since revision 1** (summary for reviewers):

| Area | Then | Now |
|---|---|---|
| Background service | systemd-only, one installer | build-tagged `service_linux.go`/`service_darwin.go` abstraction (`hasUserService`, `installUserService`, `userServiceRedirect`); `suwu service-install` command; launchd scaffolding for macOS |
| Onboarding | single wizard | sectioned: `suwu onboard --server/--password/--tls/--runtime/--tools`, review → execute → verify flow |
| Config layout | `.env` in data dir | single `~/.suwu` root (`pkg/suwudir`): `suwu.env`, `cert/`, logs, PID, socket |
| Server modes | `NO_TLS` flag | explicit `SERVER_MODE=https\|http\|https+http`, wildcard `AllowedHosts` |
| Host display | banner showed literal `auto` | `HOST=auto` resolves to the machine hostname in `CreateConfig` and `serve_suwu.sh` (wrong under WSL NAT — gap re-verified, fix points moved) |
| Platform-aware extras | — | tools catalog, LSP catalog, herdr-core, suwu-max bundles — all keyed `runtime.GOOS-GOARCH`; all WSL-safe (WSL is `linux`), none has `windows-*` entries (§10) |
| Release matrix | linux only | linux + darwin (install.sh still hardcodes `linux` — coordination note §4.7) |

---

## 1. Goal

WSL is just Linux with a Windows-adjacent network and an optional init system.
Most of Suwu already works there; the feature is about removing the handful of
places where Suwu assumes a "normal" Linux host and therefore lies to the user
or fails outright.

Success looks like this, from a fresh Ubuntu WSL distro:

```sh
curl -fsSL https://raw.githubusercontent.com/liyu1981/suwu/refs/heads/master/install.sh | sh
#   → wizard runs, no systemd crash
#   → final line prints a URL the Windows browser can actually open
#   → suwu daemon status works with no terminal open, and (if opted in at the
#     prompt) Suwu is running again after the next Windows logon
```

and, deliberately, **zero new configuration keys** for the common case.

---

## 2. What already works (baseline)

Be honest about the starting point — this is de-risking, not a port. Re-verified
against current `master`:

| Piece | Why it works in WSL |
|---|---|
| Release binary | `CGO_ENABLED=0` → static linux/amd64,arm64 runs on any WSL distro |
| `install.sh` | `uname -m` → `amd64`/`arm64`; `curl`/`tar`/`/dev/tty` all present |
| Default bind | `HOST=127.0.0.1`; WSL2 `localhostForwarding` (default on) forwards Windows `localhost` → WSL loopback |
| TLS cert | `certs.DetectHosts()` already includes `localhost` and `127.0.0.1`; certs live in `~/.suwu/cert/` |
| Local CA | served at `/ca.crt` (`pkg/server`) — the Windows browser can import it to trust the local CA (§4.6) |
| PTY state | `/proc/<pid>/cwd` and `/proc/<pid>/stat` exist under WSL; `pkg/pty/foreground_linux.go` is the live path |
| Notifications | `suwu send` unix socket at `~/.suwu/suwu.sock` (data dir per `pkg/suwudir`) |
| Upgrade | `pkg/update.FindAsset` matches `linux-<arch>` |
| Background service fallback | `cmd/Suwu/daemon.go` → `userServiceRedirect()` returns false when no unit file exists → embedded `serve_suwu.sh` (`nohup setsid`) manager works; `setsid`/`stat -c%s` are present on WSL distros |
| Tools / LSP / herdr / suwu-max | `pkg/tools`, `pkg/lsp`, `pkg/herdr`, `pkg/maxbundle` all key on `runtime.GOOS`-`GOARCH`; WSL reports `linux`, so catalogs resolve. No changes needed |
| Server features | static serve, DB browser, Dropbox, SFTP, folder sync, code explorer, Baikal, note editor are all server-side HTTP/WS — platform-agnostic |
| Dev tools | `devenv-checklist.json` shells out to `apt-get`/`dnf`/`pacman`, which WSL distros have |

**One thing the baseline does not give you:** a WSL distro does not boot at
Windows startup. Its background processes survive closing every terminal and
last until `wsl --shutdown` or a Windows restart — after that, something must
invoke `wsl.exe` before systemd (or the `nohup` daemon) can run again. systemd
inside WSL only decides *when the distro is up*; it does not make the distro
boot. This plan therefore treats "what happens across a Windows reboot" as a
Windows-side concern (§4.8), separate from the in-distro service backend (§4.3).

So the default *foreground* `suwu serve` already runs in WSL. The gaps below
are what turns "runs if you know the tricks" into "just works".

---

## 3. Concrete gaps

Each gap was re-verified against current code; anchors are function names,
which moved since revision 1.

### 3.1 No WSL detection anywhere

`grep -ri wsl` over the repo returns nothing (the only near-match is a test
name). Every platform decision is implicit: `runtime.GOOS == "linux"`. WSL
needs to be distinguishable from desktop Linux because its *browser is on
another OS* and its *init system is optional*.

### 3.2 Misleading URL when `HOST=auto`

The `auto` profile (LAN) now resolves the display host in three places, all
of which are wrong under WSL2 NAT (the Windows host cannot reach the WSL
hostname or the `172.x` NAT address):

- `pkg/auth/auth.go::CreateConfig` → when `HOST=auto`,
  `displayHost = localMachineHosts()[0]` — the WSL hostname (e.g.
  `DESKTOP-ABC`). Also adds the NAT address to `AllowedHosts` (harmless).
- `cmd/Suwu/serve_suwu.sh` → `auto)` branch sets
  `DISPLAY_HOST="$(hostname)"` (commit d1307c5 made this worse than the old
  literal `auto`, because the hostname looks plausible but is dead).
- `serve-dev.sh` → still prints the literal `auto` for `HOST=auto`
  (dev-only, lower priority).

One place is already right: `cmd/Suwu/onboard.go::displayOnboardHost` maps
`auto`/`0.0.0.0`/`::` → `localhost` for the onboarding URL. The fix is to make
the same rule the single source of truth (§4.2), not to invent it per site.

### 3.3 `hasSystemctl()` is not a systemd-liveness check — and two new traps

`cmd/Suwu/systemd.go::hasSystemctl()` only does `exec.LookPath("systemctl")`.
On a WSL distro that ships the `systemd` package but boots with PID 1 =
`init`, `/usr/bin/systemctl` exists and returns `System has not been booted
with systemd as init system (PID 1). Can't operate.`

Current consequences (re-verified; the failure shape changed since revision 1,
when onboarding aborted mid-execute):

- `onboard.go::printOnboardPreflight` prints "systemd user service is
  available" (false), gated on `hasSystemctl()`.
- `onboard.go::collectOnboardRuntime` asks "Install a systemd user service?"
  (default yes) when `hasSystemctl()`.
- `onboard.go::executeOnboardPlan` then **silently skips** the whole service
  step: both `installUserService()` and `startUserService()` are gated on
  `hasUserService()` (= unit-file presence on Linux), which is false on a
  fresh WSL distro. The user said "yes, install the service" and nothing
  happens, with no message.
- `onboard.go::verifyOnboardPlan` then runs `systemctl --user is-active
  suwu` unconditionally when `plan.startService` → onboarding **fails at the
  last step**, after config, password and certs are already written.
- **New trap 1 — `suwu service-install` is ungated.** It calls
  `installUserService()` → `installSystemdService()`, which writes the unit
  file *before* running `systemctl --user daemon-reload`. On WSL without
  systemd the reload fails, but the unit file stays on disk.
- **New trap 2 — the leftover unit file hijacks `suwu daemon`.**
  `service_linux.go::userServiceRedirect()` delegates start/stop/status/logs
  to `systemctl` whenever the unit file *exists* — regardless of whether
  systemd is booted. One failed `service-install` therefore breaks every
  `suwu daemon` subcommand until the user manually deletes
  `~/.config/systemd/user/suwu.service`.

The non-systemd path (`cmd/Suwu/daemon.go` → embedded `serve_suwu.sh`, which
uses `nohup setsid`) already exists and is solid — onboarding just never
offers or verifies it, and the redirect trap can shadow it.

### 3.4 No Windows-browser handoff

Nothing ever opens a browser (`grep` for `xdg-open`/`OpenBrowser` returns
nothing), so the WSL user must copy the URL out of the WSL terminal into
Windows themselves. WSL has first-class interop for this (`wslview`,
`explorer.exe`, `cmd.exe /c start`, `powershell.exe Start-Process`).

### 3.5 No Windows path interop for CLI

`suwu open`, `suwu code`, `suwu diff`, `suwu gitgraph` accept a path and
resolve it with `filepath.Abs`/`os.Stat` on the server
(`main.go::openMain`, `code.go`, `diff.go` — two paths —, `main.go::gitgraphMain`;
all re-verified present). A Windows user naturally types a Windows path:

```sh
suwu open 'C:\Users\me\report.pdf'      # filepath.Abs/Stat fails
suwu code '\\wsl$\Ubuntu\home\me\x'     # fails
```

`wslpath -u` bridges this; `wslpath -w` can translate back for printed output.

### 3.6 Docs say "Linux", nothing says "WSL"

`website/docs/pages/get-started.content.html` still says "Suwu runs on Linux
(amd64, arm64)". The README's Install section is silent too. A WSL user has no
idea whether that includes them, how to reach the UI from Windows, or what
happens without systemd.

---

## 4. Design

### 4.1 New package `pkg/platform`

One small package, no dependencies on the rest of Suwu, fully unit-testable by
injecting the environment and the osrelease text (mirroring the
`auth.CreateConfig(env func(string) string)` pattern).

Coordination note: `docs/MACOS_SUPPORT_PLAN.md` §4.2 defers `pkg/platform` to
this plan, and the macOS scaffolding (darwin release targets, `service_darwin.go`,
`foreground_darwin.go`) has since landed *without* it. So `OpenBrowser` should
route darwin → `open` from day one, not "when the macOS plan lands".

```go
package platform

// IsWSL reports whether the process runs under Windows Subsystem for Linux.
func IsWSL() bool

// WSLVersion returns 2, 1, or 0 when not WSL.
func WSLVersion() int

// InteropAvailable reports whether Windows executables can be launched
// (explorer.exe/cmd.exe on PATH and /mnt/c mounted). WSL2 only.
func InteropAvailable() bool

// BrowserHost returns the host the *Windows* browser should use for a server
// bound to bindHost, and ok=false when this is not WSL (caller keeps its own
// logic). Loopback and wildcard both map to "localhost"; non-loopback
// literal hosts are returned unchanged.
func BrowserHost(bindHost string) (host string, ok bool)

// WindowsToLinuxPath translates a Windows path via wslpath -u. Returns the
// input unchanged on any failure or when not WSL.
func WindowsToLinuxPath(path string) string

// LinuxToWindowsPath is the inverse (wslpath -w).
func LinuxToWindowsPath(path string) string

// OpenBrowser opens url with the platform's browser, preferring Windows
// interop under WSL. Returns an error only when no launcher succeeded.
func OpenBrowser(url string) error
```

Detection heuristics, in order:

1. `WSL_DISTRO_NAME` or `WSL_INTEROP` set → WSL.
2. `/proc/sys/kernel/osrelease` or `/proc/version` contains
   `microsoft`/`WSL` (case-insensitive) → WSL.
3. Version: `WSL_INTEROP` set → 2; osrelease contains `WSL2` → 2;
   osrelease contains `4.4.0` / `Microsoft` (capital) → 1; else 2 when
   `/mnt/c` exists, otherwise unknown.

Detection is split into a pure function so tests do not depend on the host:

```go
type probe struct {
    getenv     func(string) string
    osrelease  string // contents of /proc/sys/kernel/osrelease
    version    string // contents of /proc/version
    lookPath   func(string) (string, error)
    stat       func(string) error
}
func detect(p probe) info
```

`IsWSL()`, `WSLVersion()`, etc. are thin wrappers around a package-level
`detect(defaultProbe())`.

### 4.2 Correct host display

Single source of truth so the banner, the daemon script, and onboarding agree.

- Add `platform.BrowserHost(bindHost)` and call it:
  - in `auth.CreateConfig`, so under WSL `DisplayHost` becomes `localhost`
    for loopback, wildcard and `auto` binds alike. `printBanner` already
    prints `cfg.DisplayHost`, so it follows automatically. Keep the hostname
    and NAT IPs in `AllowedHosts` — harmless and useful for mirrored
    networking.
  - in `serve_suwu.sh`, whose `auto)` branch currently sets
    `DISPLAY_HOST="$(hostname)"`. Mirror the rule with a small helper, because
    the script prints its own URL before the Go banner:

    ```sh
    is_wsl() { grep -qiE 'microsoft|wsl' /proc/sys/kernel/osrelease /proc/version 2>/dev/null; }
    ```

    When `is_wsl` and the host is `auto`/wildcard, set `DISPLAY_HOST=localhost`
    (keep the `(bound to 0.0.0.0)` note).
  - `onboard.go::displayOnboardHost` already maps to `localhost`; keep it, and
    make the review line and the final "Open:" line use the same helper as the
    banner so they cannot drift.
  - `serve-dev.sh`: dev-only, same one-line treatment or leave with a comment.

- For the **LAN** profile under WSL, do not pretend auto-detection works.
  Print an explicit note in `printBanner` / onboarding review:

  > Running inside WSL: Windows can reach this server on `localhost`.
  > To reach it from other devices, expose the port on Windows
  > (`netsh interface portproxy add v4tov4 listenport=8181 listenaddress=0.0.0.0
  > connectport=8181 connectaddress=127.0.0.1` + a firewall rule) and use the
  > Windows machine's LAN IP.

  An optional later best-effort can discover the Windows LAN IP via
  `powershell.exe -NoProfile -Command "(Get-NetIPAddress …)"`, but the plan
  does not depend on it.

### 4.3 systemd liveness, the service abstraction, and the runtime fallback

Revision 1 proposed a parallel `serviceBackend` enum; the codebase now has a
better foundation: `cmd/Suwu/service_linux.go` / `service_darwin.go` expose
`hasUserService()`, `installUserService()`, `startUserService()` and
`userServiceRedirect()`. The WSL work plugs into that abstraction instead of
bypassing it.

**Liveness check.** Replace path-presence with the standard `sd_booted()`
heuristic in `cmd/Suwu/systemd.go`:

```go
// systemdBooted reports whether systemd is PID 1. /run/systemd/system is the
// directory systemd itself creates (sd_booted()); it is absent on WSL and
// containers that boot a different init.
func systemdBooted() bool {
    fi, err := os.Stat("/run/systemd/system")
    return err == nil && fi.IsDir()
}

// systemdUsable is the check every caller should use.
func systemdUsable() bool { return hasSystemctl() && systemdBooted() }
```

Keep `hasSystemctl()` (still meaningful for "the CLI exists"), but:

- `printOnboardPreflight` → uses `systemdUsable()`; under WSL without systemd
  print the enable snippet (§ below) instead of "available".
- `collectOnboardRuntime` → only offers the systemd service when
  `systemdUsable()`. Otherwise it offers the daemon backend (§ below) and the
  review screen shows `Service: background daemon (no systemd)`.
- `service_linux.go::hasUserService()` → becomes
  `systemdBooted() && hasSystemdUserService()`, so a stale unit file on a
  no-systemd WSL distro cannot make `userServiceRedirect()` send
  `suwu daemon start/stop/status` into a failing `systemctl` (new trap 2).
  The daemon then falls through to the embedded bash manager, which is the
  correct behavior — the trap self-heals even before the user cleans up.
- `installSystemdService()` → check `systemdBooted()` first and return a
  typed, non-fatal error without writing anything when it is false; and if
  `daemon-reload` or `enable` fails *after* the unit file was written, remove
  the file again so a failed install never leaves the trap behind (new trap 1).
  This also fixes `suwu service-install`, which currently calls the ungated
  installer directly.
- `verifyOnboardPlan` → only run `systemctl --user is-active` when the chosen
  backend is systemd. When the backend is the bash daemon, verify with
  `suwu daemon status` (exit code) / the PID file instead — onboarding must
  not end in a hard failure for a backend that never existed.
- `executeOnboardPlan`'s "Configuring background service" step must never
  silently skip: if the user opted into a service but it is unusable, say so
  and either start the daemon (with the user's consent captured in the plan)
  or print the exact manual step.

**Backend representation.** Extend `onboardPlan` with an explicit backend so
the two paths are not entangled and section-only runs (`suwu onboard
--runtime`) stay honest:

```go
type serviceBackend string
const (
    serviceNone    serviceBackend = "none"
    serviceSystemd serviceBackend = "systemd"
    serviceDaemon  serviceBackend = "daemon" // nohup+setsid via serve_suwu.sh
)
```

The backend decides how Suwu restarts *inside a running distro*. It is
orthogonal to whether the distro boots at Windows logon — neither backend
survives a Windows restart on its own. See §4.8. (The macOS plan §4.4 wants
the same abstraction for launchd; when that lands, `serviceBackend` is the
place to extend it — do not build a second mechanism here.)

**When systemd is not usable** (the WSL default), onboarding offers:

1. *Start Suwu in the background now (no systemd)* — runs the existing
   `suwu daemon start` path (`cmd/Suwu/daemon.go`), default on.
2. *Enable systemd for this distro* — prints, and offers (with `sudo`) to
   write:

   ```ini
   # /etc/wsl.conf
   [boot]
   systemd=true
   ```

   followed by: "In Windows, run `wsl --shutdown`, then reopen the distro."
   Never write `/etc/wsl.conf` silently; append/merge carefully if the file
   already exists, and back it up first (reuse the onboarding backup idiom).
3. *Autostart on Linux shell login* — optional guarded snippet appended to
   `~/.profile` (only when the user chose the daemon backend and declined
   systemd). This is distinct from the Windows logon task in §4.8: it fires
   when a *WSL shell* starts, not when the Windows user logs in:

   ```sh
   # Start Suwu if it is not already running.
   command -v suwu >/dev/null 2>&1 && suwu daemon status >/dev/null 2>&1 || \
     { command -v suwu >/dev/null 2>&1 && suwu daemon start >/dev/null 2>&1; }
   ```

   Keep this off by default — a login that silently spawns a daemon is
   surprising — and only offer it when `platform.IsWSL()`.

### 4.4 Browser handoff (opt-in)

Add `openBrowser(url) error` in `pkg/platform` and a flag on the foreground
server:

```sh
suwu serve --open        # open the default browser at the banner URL
SUWU_OPEN_BROWSER=true   # environment/default equivalent (onboard can set it)
```

- Non-WSL Linux → `xdg-open`; macOS → `open`; Windows (native, future) →
  `rundll32 url.dll,FileProtocolHandler`.
- WSL → try, in order: `wslview` (wslu), `explorer.exe`,
  `cmd.exe /c start "" <url>`,
  `powershell.exe -NoProfile -Command Start-Process <url>`.
- **Never** auto-open from `suwu daemon start` or from systemd — background
  services must not spawn Windows processes. Only the foreground
  `suwu serve --open` (and an explicit `suwu open-url`-style helper, if we
  want one) opens anything.
- Quoting: pass the URL as a single `exec.Command` argument; do not
  shell-interpolate it. For `cmd.exe`, `start` and an empty title argument are
  required so a URL containing `&` cannot be re-split.

### 4.5 Windows path interop

At the CLI edge only — the server keeps receiving Linux paths. Re-verified
command list: `open` (`main.go::openMain`), `code` (`code.go`), `diff`
(`diff.go`, two path args), `gitgraph` (`main.go::gitgraphMain`).

Run each path argument through `platform.WindowsToLinuxPath` before
`filepath.Abs`/`Stat`. Detection regex: `^[A-Za-z]:[\\/]` or `^\\\\` (UNC,
including `\\wsl$\...`). Internally call `wslpath -u` via `exec.Command` with
the path as one argument; on any error return the original string so non-WSL
and broken-interop cases are unchanged.

Browser-driven features (code explorer file tree, Dropbox, SFTP, folder sync,
static serve) receive Linux paths from the server's own UI — no changes.

Optional, lower value: translate paths **back** with `wslpath -w` in
human-facing output ("opened /home/me/x" → also show `\\wsl$\Ubuntu\home\me\x`).
Defer unless users ask.

### 4.6 Onboarding WSL profile

No new top-level profile is required — "Local workstation / LAN / reverse
proxy" already describe intent, and the wizard is now sectioned
(`--server/--password/--tls/--runtime/--tools`). Make the *preflight and
runtime* WSL-aware instead:

- Preflight line: `ℹ️  running inside WSL (WSL2, systemd off)`.
- Local profile under WSL: keep `HOST=127.0.0.1`, but label it explicitly
  "reachable from the Windows browser at https://localhost:8181".
- TLS hosts: unchanged — `certs.DetectHosts()` already covers `localhost`,
  so no cert regeneration is needed when the browser uses `localhost`.
- **Windows-side CA trust (new since revision 1):** the local CA is served at
  `/ca.crt` (`pkg/server`, commit 88abf30). The final onboarding output (and
  docs) should tell the Windows user how to import it once
  (double-click → Local Machine/Current User → Trusted Root, or
  `certutil -addstore`), otherwise every visit shows a cert warning in the
  Windows browser.
- Generated config comment: when WSL, add a line to `envExample`
  (`~/.suwu/suwu.env`, written by onboard) documenting the portproxy recipe
  for LAN use — revision 1 said ".env", which no longer exists.

### 4.7 `install.sh`

Works as-is on WSL; add one WSL-aware courtesy after install:

- If `/proc/version`/`osrelease` matches WSL, print the "open this on Windows"
  hint (and, when `SUWU_OPEN_BROWSER`/`--open` is used later, nothing more).
- Do **not** attempt to write `/etc/wsl.conf` or run Windows commands from the
  installer; that belongs to onboarding where it can prompt.
- **Coordination (new):** `docs/MACOS_SUPPORT_PLAN.md` §4.1 also touches
  `install.sh` (OS detection — it currently hardcodes `linux-${ARCH}` even
  though the release matrix now builds darwin artifacts). Whichever plan lands
  first should add the `uname -s` → `OS` detection; the WSL work then only
  adds the hint. Do not make two conflicting edits to the same file.

### 4.8 Windows logon autostart (opt-in)

Systemd + linger makes Suwu start at *distro* boot with no login shell, but the
distro only boots when something invokes `wsl.exe` (§2, §4.3). Neither service
backend survives a Windows restart by itself.

So, when `platform.IsWSL()`, onboarding offers **one** Windows-side trigger —
"Start Suwu automatically when you log in to Windows" — and it is **default
off**. It is offered for **both** backends (systemd and the plain daemon),
because both need the distro to be booted.

- Registers a per-user Scheduled Task through interop (`schtasks.exe`):

  ```
  schtasks.exe /Create /TN "Suwu" /SC ONLOGON /RL LIMITED /F \
      /TR "wsl.exe -d <distro> -e /bin/true"
  ```

  `wsl.exe` is `%SystemRoot%\System32\wsl.exe`; `<distro>` is
  `$WSL_DISTRO_NAME`. The `/bin/true` call only boots the distro — systemd's
  linger user service (or the `~/.profile` guard) then starts Suwu. An
  `ONLOGON` task for the current user needs no admin rights.
- `ONLOGON` fires when the Windows user logs in, not at Windows boot before
  login. A true `ONSTART` task needs admin/service credentials and is out of
  scope (§8); say so in the prompt so the choice is honest.
- The runtime step gains `plan.windowsLogonAutostart bool` (default `false`),
  and the review screen shows it as `Autostart (Windows logon): off`.
- Reversible without re-running the wizard: ship
  `suwu wsl-autostart {enable|disable|status}` (interop wrapper around
  `schtasks.exe /Create|/Delete|/Query /TN Suwu`), and have `suwu daemon
  uninstall` / the onboarding uninstall path delete the task too.
- Probe interop first (`platform.InteropAvailable()`). If `schtasks.exe` is
  missing or fails, print the exact command for the user to run in an elevated
  Windows PowerShell and continue onboarding instead of aborting.
- Never register silently, never when not on WSL, and never for a distro other
  than the one Suwu is running in.

---

## 5. Phases

Ordered so each phase is independently shippable and reviewable.

| Phase | Deliverable | Files |
|---|---|---|
| **1** | `pkg/platform` detection + tests; `systemdBooted()`/`systemdUsable()` + tests | `pkg/platform/*.go`, `cmd/Suwu/systemd.go`, `cmd/Suwu/service_linux.go` |
| **2** | Correct URL: `BrowserHost` wired into `auth.CreateConfig`; `serve_suwu.sh` `auto)` branch; banner WSL note; onboard review consistency | `pkg/auth/auth.go`, `cmd/Suwu/main.go`, `cmd/Suwu/serve_suwu.sh`, `cmd/Suwu/onboard.go`, `serve-dev.sh` |
| **3** | Onboarding no longer lies or fails without systemd: backend field, daemon fallback offered + verified, `service-install` gated, stale-unit cleanup (both traps), `/etc/wsl.conf` guidance; **opt-in Windows logon autostart task + `suwu wsl-autostart` helper** | `cmd/Suwu/onboard.go`, `cmd/Suwu/daemon.go`, `cmd/Suwu/systemd.go`, `cmd/Suwu/service_linux.go`, new `cmd/Suwu/wsl.go`, `pkg/platform/*.go` |
| **4** | `suwu serve --open` / `SUWU_OPEN_BROWSER` with WSL interop | `pkg/platform/*.go`, `cmd/Suwu/main.go` |
| **5** | Windows path translation in `open`/`code`/`diff`/`gitgraph` | `cmd/Suwu/{main,code,diff}.go` |
| **6** | Docs: get-started WSL section, README, `suwu.env` comment, Windows CA-import note, upgrade page note | `website/docs/pages/get-started.content.html`, `README.md`, `cmd/Suwu/onboard.go` (`envExample`) |

Phases 1–3 are the real feature (it "runs and stays running"); 4–6 are polish
and can slip without blocking the goal. Phase 3 contains both newly-found
traps (§3.3) and must not ship before them.

---

## 6. Testing

**Unit (Go)**

- `pkg/platform`: table-driven `detect()` tests over osrelease/version/env
  combinations → WSL none/1/2; `BrowserHost` for loopback, `0.0.0.0`, `::`,
  `auto`, literal host; non-WSL passthrough.
- Path regex + `WindowsToLinuxPath` with a fake `wslpath` (inject the runner,
  or use a `PATH` shim in a `t.TempDir()` test).
- `systemdUsable()` with an injectable stat dir; assert `onboardPlan` picks
  `serviceDaemon` when `!systemdBooted`.
- `service_linux.go`: `hasUserService()` false when a unit file exists but
  systemd is not booted (trap 2); `userServiceRedirect` falls through to the
  bash manager in that case.
- `installSystemdService`: with an injectable executor, assert (a) nothing is
  written when `!systemdBooted`, and (b) the unit file is removed when
  `daemon-reload` fails (trap 1). Also for `suwu service-install`.
- Windows logon autostart: inject the interop runner and assert the exact
  `schtasks.exe /Create … /TR "wsl.exe -d <distro> -e /bin/true"` arguments,
  that the plan default is `false`, and that the option is only surfaced when
  `platform.IsWSL()`.
- Onboarding: extend the existing `cmd/Suwu/onboard_test.go` pattern —
  preflight/review pure functions pinned with golden tests; `verifyOnboardPlan`
  with `serviceDaemon` verifies via the daemon status path, not `systemctl`.
- Banner: refactor the display-host decision into a pure function and pin it
  with a golden test (mirrors the existing preflight tests).
- `serve_suwu.sh` WSL branch: assert the script contains the `is_wsl` guard and
  maps `auto` → `localhost` when the marker file is present (pattern used by
  the existing shell-script checks).

**Manual matrix (document in the plan PR, not automated CI)**

| Env | systemd | Expected |
|---|---|---|
| WSL2 Ubuntu, default | off | install → onboard succeeds → `suwu daemon status` running → Windows browser opens `https://localhost:8181` |
| WSL2 Ubuntu, `[boot] systemd=true` | on | onboarding installs `suwu.service`; Suwu runs with no terminal open and returns whenever the distro is started again — it does **not** survive `wsl --shutdown` on its own |
| WSL2 + Windows logon task opted in | either | after `wsl --shutdown` then a Windows logon, the distro boots and Suwu is running with no user action |
| WSL2 + Windows logon task declined | either | Suwu stays down after `wsl --shutdown` until a terminal or another `wsl.exe` call boots the distro (expected) |
| WSL2, failed `suwu service-install` (simulated) | off | clear error, **no unit file left behind**, `suwu daemon start` still works afterwards |
| WSL1 Ubuntu | n/a | `HOST=127.0.0.1`, localhost works (shared stack) |
| WSL2, `HOST=auto` | either | banner/Copy URL shows `localhost`, not the NAT IP/hostname |
| WSL2 + `networkingMode=mirrored` | either | localhost works; LAN note still accurate |
| Native Linux (regression) | on | banner/onboard/daemon unchanged |

CI stays Linux-only; the platform package is tested by injection, so no WSL
runner is required. (The macOS plan wants a `macos-latest` CI job; unrelated
here.)

---

## 7. Documentation

- `website/docs/pages/get-started.content.html`: a short **"Windows (WSL)"**
  section after Install — install command, "open the printed URL in your
  Windows browser", a callout for "no systemd? onboarding starts the
  built-in daemon; or enable systemd in `/etc/wsl.conf`", and the one-time
  Windows CA-import step (`/ca.crt`). Document the opt-in Windows logon task
  (what it does, that it is off by default, and how to remove it with
  `suwu wsl-autostart disable`).
- `README.md`: one bullet/paragraph under Install.
- `envExample` in `onboard.go` (`~/.suwu/suwu.env`): comment on `HOST` noting
  WSL loopback reachability and the portproxy recipe.
- `upgrading.html`: note that `suwu upgrade` is unaffected (it replaces a
  Linux binary inside the distro).

---

## 8. Out of scope

- **Windows-native build.** Suwu stays a Linux binary; WSL is the supported
  Windows target. Revision 2 re-assessed this with fresh evidence (§10) and
  the recommendation is unchanged: it remains a separate project. The full
  research lives in `docs/NATIVE_WINDOWS_SUPPORT_PLAN.md`.
- **Auto-configuring Windows firewall/portproxy.** Requires admin and touches
  the host OS; we print the commands, we do not run them.
- **Windows clipboard bridging / OSC 52 to the Win32 clipboard.** The browser
  owns the clipboard; on `localhost` the secure-context clipboard APIs already
  work. Revisit only if users report a gap.
- **X display / `xvfb` graphic tile under WSL.** WSLg provides `:0`, but the
  `pkg/xdisplay` capture path (Xorg + xdotool + picom) is a separate feature;
  it should degrade with the existing dependency error, not gain WSL code here.
- **`suwu send` from PowerShell without `wsl.exe`.** A Windows-side client
  would need a TCP/HTTP notification endpoint; not part of WSL support.
- **Windows-boot (`ONSTART`) autostart.** Starting the distro before any user
  logs in needs admin/service credentials; only the per-user `ONLOGON` task is
  offered (§4.8).
- **macOS service-backend wording in onboarding.** Owned by
  `docs/MACOS_SUPPORT_PLAN.md` §4.4/§4.8; this plan only adds the
  `serviceBackend` seam it can extend.

---

## 9. Open questions

1. **`auto` on WSL: should it bind `127.0.0.1` or `0.0.0.0`?** `auto` today
   means "bind all interfaces". On WSL that needlessly exposes the server to
   the distro's NAT network. Proposal: under WSL, keep `auto` semantics for
   LAN/portproxy users but set the *display* host to `localhost` and print the
   exposure warning. Alternative: define a `wsl` profile that binds loopback
   and documents portproxy separately. Decide during phase 2.
2. **Should onboarding write `/etc/wsl.conf`?** It is the single most useful
   WSL fix (gets real systemd), but it edits a host-level file. Proposal:
   prompt, back up, and only append a `[boot]` section that is missing;
   default to *printing* the snippet unless the user opts in.
3. **Windows logon autostart is in scope as opt-in** (decided in revision 1):
   onboarding offers a per-user `ONLOGON` Scheduled Task, **default off**,
   removable via `suwu wsl-autostart disable`. Open sub-question: exact task
   name (proposal `Suwu`) and whether `suwu daemon uninstall` should delete
   the task automatically. The Linux-side `~/.profile` login autostart stays
   deferred to a later ask.
4. **`wslview` vs. `explorer.exe` first.** `wslview` is a separate package
   (wslu) and not installed everywhere; `explorer.exe <url>` opens the default
   browser but can flash an Explorer window. Try `wslview` first, fall back
   to `explorer.exe`/`cmd start`.
5. **Naming.** `pkg/platform` vs. folding the helpers into `pkg/auth` (host)
   and `cmd/Suwu` (everything else). A dedicated package keeps `auth` free of
   process-spawning and is easier to test; the macOS plan already assumes it
   (§4.2 of that plan). Confirm no name collision with existing `platform`
   symbols (`pkg/server/update.go` has a local `platform` variable).
6. **`install.sh` OS detection sequencing** (new): the macOS plan needs
   `uname -s` detection in the same file this plan touches for the WSL hint.
   Whichever phase lands first owns the detection; coordinate before editing.
7. **Stale-unit cleanup: automatic or offered?** (new) §4.3 proposes
   `installSystemdService` never leaves a unit file behind on failure, and
   `hasUserService()` requiring `systemdBooted()`. Should onboarding *also*
   detect an existing stale unit on a no-systemd distro and offer to remove
   it during the runtime section? Proposal: yes, as part of the trap-2 fix.
8. **Native Windows deferral confirmed?** (new) See §10. Recommendation:
   confirm WSL as the supported Windows path and close this question.

---

## 10. Native Windows port — assessment (revision 2 research)

Revision 1 dismissed the native `.exe` port in one line ("a different
project"). The evidence below is recorded so the scope decision can be
revisited on facts rather than on the one-liner. **Recommendation: keep it
out of scope; WSL remains the supported Windows path.**

**What is closer than in October 2026:**

- `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./...` now fails in
  exactly **two packages**: `pkg/pty` (no `foregroundPgid` on Windows;
  `syscall.Kill` in `session.go`) and `pkg/xdisplay` (`syscall.Kill`).
  Everything else compiles, and the heavy subsystems are pure Go —
  `modernc.org/sqlite`, wazero-backed `qjs` (extensions) and
  `libghostty-vt` (terminal emulation), `coder/websocket`, pure-Go
  MySQL/Postgres drivers. A ConPTY backend exists too:
  `charmbracelet/x/xpty` v0.1.2 (already a transitive dep via `huh`) wraps
  Windows ConPTY behind a PTY interface — note that `creack/pty` v1.1.24
  itself does **not** support Windows (`start_windows.go` returns
  `ErrUnsupported`). Full assessment: `docs/NATIVE_WINDOWS_SUPPORT_PLAN.md`.
- The tools/LSP/herdr/suwu-max platform machinery (`PlatformKey(goos,
  goarch)`) is generic; it would accept `windows-*` entries without code
  changes.

**What is still missing or wrong at runtime:**

- **No POSIX shell story.** Sessions spawn `$SHELL`; Windows users have
  cmd/PowerShell. The terminal, `suwu send`, the daemon script
  (`serve_suwu.sh` is bash), and the devenv checklist all assume a POSIX
  shell. ConPTY gives a PTY, not a shell ecosystem.
- **Process model.** `syscall.Kill(-pgid, …)`, `setsid`, process-group
  foreground detection (`/proc`-based on Linux, stubbed elsewhere) and
  signal semantics need a Windows implementation; session restore (CWD +
  foreground command) would silently degrade like `foreground_darwin.go` does
  today unless written properly.
- **Catalogs have no Windows builds.** `tools/catalog.json` and
  `lsp/catalog.json` only carry `linux-*` and `darwin-*`; herdr-core has no
  Windows build at all. ripgrep/fzf/git tooling/LSP servers would each need
  pinned Windows assets.
- **Upgrade mechanism.** `suwu upgrade` replaces the binary in place;
  Windows locks running executables, so it needs a staged-rename or
  helper-process strategy.
- **`pkg/xdisplay`** is X11-only (Xorg + xdotool + picom); a native Windows
  screen-capture tile is its own feature (Graphics Capture API).
- **Unix sockets.** `suwu send` uses a unix-domain socket; Win10+ has AF_UNIX
  in Winsock, but this needs verification, plus the path-length/name rules.
- **Installer.** `install.sh` is POSIX `sh`; a Windows path means PowerShell
  or a `.exe`/`.msi` installer, plus SmartScreen/signing considerations.

**Verdict:** the compile-side distance is small, but the runtime port is a
genuine second-platform project (shell model, process/signal semantics,
catalog assets, upgrade, installer, signing) with no user-facing payoff over
WSL, which already delivers the browser-on-Windows workflow through
`localhost` forwarding. Keep WSL; revisit native Windows only if WSL proves
insufficient for real users.