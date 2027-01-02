# Running Suwu natively on Windows — Feature Plan (research)

> **Status:** research complete, implementation not started. This doc is the
> research half of the "Windows platform support" effort; the supported,
> shippable Windows path remains WSL (`docs/WSL_SUPPORT_PLAN.md`). This plan
> assesses what a **native Windows app** — `suwu.exe`, no WSL required, with
> **PowerShell** as a first-class shell and automation language — would take,
> and which features survive, degrade, or are impossible.
> **Research date:** 2027-01-02, against `master` @ v0.1.21.

Companion docs: `docs/WSL_SUPPORT_PLAN.md` (WSL path, §10 cross-references
this doc), `docs/MACOS_SUPPORT_PLAN.md` (the template this plan follows),
`docs/TOOLS_PLAN.md` (tools catalog), `docs/INSTALL_PLAN.md`.

---

## 1. Goal and framing

"Native Windows support" means:

1. `suwu.exe` runs as a normal Windows process — no WSL, no POSIX layer.
   **Target: Windows 10 1809+** (ConPTY's floor; AF_UNIX needs only 1803+).
   **Architecture: x86_64 (amd64) only** — arm64 deferred (§7 decisions,
   2027-01-02). Testing reality: the maintainer is on Win11 and will test on
   Win11; Win10 1809+ is the support target without dedicated test hardware
   (best-effort, document known 10-only gaps).
2. Terminal sessions run **PowerShell 7 (`pwsh.exe`) — the only supported
   shell** (decision 2027-01-02: no `powershell.exe`/`cmd.exe` fallbacks, no
   WSL shells; keep it simple). Windows-side operations (service, install,
   logs) use PowerShell/Win32 idioms instead of bash.
3. The feature set is inventoried honestly: what keeps working unchanged,
   what needs porting work, and what is **impossible** on Windows and should
   be hidden or replaced rather than emulated.

Relationship to WSL support: **complementary, not competing.** WSL remains the
recommended path for POSIX-centric workflows and is far cheaper to ship. The
native port is a second platform, not a replacement; UNC file access to WSL
distro trees (§4.4) is the only overlap.

---

## 2. Baseline — what already works (verified, not assumed)

| Piece | Evidence |
|---|---|
| Compile distance | `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./...` fails in exactly **two packages**: `pkg/pty` (`foregroundPgid` undefined, `syscall.Kill` in `session.go`) and `pkg/xdisplay` (`syscall.Kill`). Everything else compiles today. |
| Cross-platform PTY library | `charmbracelet/x/xpty` v0.1.2 — **already a transitive dependency** (via `charmbracelet/huh`) — provides a unified `Pty` interface: ConPTY on Windows (`conpty_windows.go`), Unix PTY elsewhere, `Resize`, and `WaitProcess()` working around golang/go#62710 (`cmd.Wait()` broken with ConPTY). |
| ⚠️ Correction | `creack/pty` v1.1.24 does **not** support Windows: `start_windows.go` returns `ErrUnsupported` (the `erikgeiser/coninput` dep is bubbletea's console *input*, not a PTY). The WSL plan §10 originally claimed otherwise; corrected there. ConPTY must come from `xpty` (or a vendored patch). |
| Terminal emulation | `pkg/vt` runs libghostty-vt 1.0 as WASM under wazero — pure Go, platform-independent. |
| Extensions / scripting | `pkg/gqjs` (QuickJS via wazero), `suwu gq`, `suwu ext-run` — pure Go/WASM. `gqjs` already reports `runtime.GOOS` to scripts. |
| Data | `modernc.org/sqlite` (pure Go), pure-Go MySQL/Postgres drivers → DB Browser tile. |
| Server | `coder/websocket`, `net/http`, Go TLS — unaffected. Certs via `pkg/gencerts` — pure Go. |
| Data dir | `pkg/suwudir` uses `os.UserHomeDir()` → `%USERPROFILE%\.suwu`; `~` expansion handled. |
| Onboarding TUI | `huh`/`bubbletea` are Windows-native (that's what `coninput` is for); `requireInteractiveOnboarding` already handles Cygwin TTYs. Runs in Windows Terminal or conhost. |
| Folder Sync | `pkg/server/sync.go` is pure `filepath`, never follows symlinks — Windows-friendly by construction. |
| Agent skills | `suwu agent` writes home-relative skill dirs (`.claude/skills`, `.config/opencode/skills`, …) via `filepath.Join` — portable; opencode/pi/claude all run on Windows. |
| SSH install | `suwu install-to` uses `golang.org/x/crypto/ssh` — portable. |
| AF_UNIX sockets | Go's `syscall` defines `AF_UNIX` on Windows (Win10 1803+); file-based unix sockets are the only kind Suwu needs (`~/.suwu/suwu.sock`). PowerShell 7's .NET can speak AF_UNIX; Windows PowerShell 5.1 cannot. |
| herdr-core on Windows | **Verified available** (2027-01-02): the pinned 0.1.23 release manifest carries `windows-x86_64` (`herdr-core-windows-x86_64.zip`, sha256 pinned); upstream ships an `install.ps1` (`irm …/install.ps1 \| iex` → `%LOCALAPPDATA%\Programs\herdr-core`, no admin). The bundle carries `herdr-core.exe` + `conpty\conpty.dll` (Microsoft's ConPTY beside it). x64-only — no arm64 build. See §3.12. |
| Upgrade mechanism | `pkg/update` replaces the binary via **rename** (`suwu.exe` → `.bak`, new file into place). Renaming a *running* `.exe` is allowed on Windows (the image section keeps the file alive); deleting a running exe is not — see §3.16. |
| Build-tagged seams already present | `pkg/pty/foreground_{linux,darwin}.go`, `pkg/server/forward_ports_{linux,darwin}.go`, `pkg/bindir/lock_{unix,other}.go`, `cmd/Suwu/service_{linux,darwin}.go` — the codebase already splits platform code by build tag; Windows just needs its half of each. |
| Orphaned code | `cmd/Suwu/devenv.go` + `devenv-checklist.json` are no longer wired to any command (the Tools screen + `pkg/tools` catalog own tool installation now). Irrelevant to this port. |

---

## 3. Platform gaps (concrete, with code anchors)

### 3.1 PTY backend — the hard 20%

`pkg/pty.Session` is built on `creack/pty` (`StartWithSize`, `Setsize`,
`cmd.Process.Kill`, `cmd.Wait`). On Windows:

- `creack/pty` returns `ErrUnsupported` → sessions cannot start at all.
- The fix is a Windows backend in `pkg/pty` built on `xpty`/ConPTY:
  `NewPty(cols, rows)` → attach `cmd.Stdin/Stdout/Stderr` → `Start` →
  `Resize` → `WaitProcess`. ConPTY gives a real VT100-ish stream, which
  libghostty-vt consumes unchanged.
- ConPTY has **no POSIX signals**: no SIGTERM/SIGINT to the shell, no
  process groups. Session `Kill()` becomes closing the ConPTY handle +
  killing the process; `Wait()` must use `xpty.WaitProcess` (the Go runtime
  bug golang/go#62710 makes `cmd.Wait()` hang/misbehave with ConPTY).

**Implemented (P1, 2027-01-03).** The backend is split per platform rather
than unified on xpty: xpty's `UnixPty` is *not* a drop-in for
`creack/pty.StartWithSize` — it does not set `Setsid`/`Setctty` (job control
and foreground process-group detection depend on them) and it keeps the
slave fd open in the parent, so the master read never sees EOF when the
shell exits. Therefore `backend_unix.go` keeps `creack/pty` (unchanged
behaviour) and `backend_windows.go` uses xpty's ConPTY, both behind a small
`ptm` interface. `Wait()` routes through `xpty.WaitProcess` on every
platform; note that `os.Process.Wait` reports a non-zero exit with a **nil**
error on Windows, so the exit code is read from `ProcessState`, not from the
error type. Verified: Linux build + tests green; `GOOS=windows` build + vet
green for `pkg/pty`/`pkg/session`/`pkg/server`; gofmt clean.

### 3.2 Session state — CWD and foreground detection

`pkg/pty/foreground_linux.go` reads `/proc/<pid>/cwd` and `tpgid`;
`foreground_darwin.go` is already an empty stub that degrades gracefully.
Windows has neither `/proc` nor process groups:

- **Build failure — fixed (P1):** `SignalForeground` moved out of the shared
  `session.go` into `signal_unix.go`/`signal_windows.go`; the Windows variant
  is a documented no-op (the unstarted-session check is kept so tests behave
  identically). The call site (`pkg/session` `Refresh`) now passes the
  platform-neutral `pty.RepaintSignal` token instead of naming
  `syscall.SIGWINCH` (undefined on Windows).
- **SIGWINCH repaint hack** — resolved as "skip on Windows": the browser-side
  reset already rebuilds from the server's VT mirror, so the no-op is
  acceptable for v1. (The ConPTY same-size resize wake-up remains a P6
  option if repaint gaps surface on real hardware.)
- **CWD restore on refresh** degrades to the darwin behavior (empty) unless
  shell integration is added: PowerShell can emit **OSC 7** (`file:///C:/...`)
  from its prompt; a small OSC 7 parser in the session layer (or libghostty-vt
  if it exposes it — unverified) would restore CWD without `/proc`. Optional
  phase, not a v1 requirement.
- **Mouse-report heuristic** (`StripMouseReports` gated on foreground state)
  applies unconditionally when state is unknown — same as today on darwin.
  `foreground_windows.go` (P1) returns `"", ""`, so stripping is on for every
  Windows session. Acceptable.

### 3.3 Shell detection and choice

`pkg/pty/session.go` uses `$SHELL`, falling back to `/bin/bash` — wrong on
Windows (unset → `/bin/bash` → `exec` fails). Needs a Windows shell resolver.

**Scope decisions (2027-01-02), keep it simple:**

- WSL shells are out of scope for the native port — Linux shells remain the
  WSL plan's territory.
- **`pwsh.exe` (PowerShell 7) is the only supported shell.** No
  `powershell.exe` (5.1) or `cmd.exe` fallback, no shell picker.

So the resolver is a single check: locate `pwsh.exe` (`exec.LookPath`).
When it is missing, the session fails with an actionable message —
"PowerShell 7 is required: `winget install Microsoft.PowerShell` (or the MSI
from github.com/PowerShell/PowerShell/releases)" — rather than silently
degrading to a worse shell. `install.ps1` checks the prerequisite up front
(§3.15), and onboarding reports it in preflight.

suwu spawns the shell itself (`exec.Command(shell)`, no `-NoProfile`), so it
controls the launch environment and whether the user's `$PROFILE` loads.
Set `TERM`-family env vars only where meaningful (§3.19).

### 3.4 `syscall.Exec` — three call sites (compiles; EWINDOWS stub; fixed in P3)

Correction to the original assessment: `syscall.Exec` **exists** in Go's
Windows `syscall` package with the repo's toolchain (Go 1.27 —
`GOOS=windows go doc syscall.Exec` resolves). All three call sites compile
unchanged; the original "does not exist on Windows (compile error)" claim
was wrong:

- `cmd/Suwu/tools.go:563` (`runTool` — `suwu exec`): compiles; keeps its
  spawn-and-wait fallback for when `Exec` fails at runtime.
- `cmd/Suwu/hc.go:26` (`suwu hc`): compiles.
- `pkg/maxbundle/cli.go:153` (suwu-max bootstrap): compiles; moot anyway —
  suwu-max is out of Windows scope (§3.14).

**Implemented (P3, 2027-01-03):** `go doc` resolves the symbol, but
`$GOROOT/src/syscall/exec_windows.go:453` shows the entire function body is
`return EWINDOWS` — the symbol exists, the capability does not. On Windows
`Exec` therefore never succeeds at *runtime*:

- `runTool`'s spawn-and-wait fallback already covered `suwu exec`, but the
  failed `Exec` call was wasted work; `runTool` now skips `Exec` entirely on
  Windows (`runtime.GOOS` branch) and goes straight to spawn-and-wait.
- `suwu hc` had **no** fallback — `Exec` fails → error + exit 1, so `suwu hc`
  was broken on Windows. It now spawns-and-waits with inherited stdio and
  passes the exit code through (same pattern as runTool's fallback).
- `pkg/maxbundle/cli.go` has its own fallback, but suwu-max is out of scope
  (§3.14) — left alone.

The verified Windows `syscall` symbol matrix (Go 1.27, `go doc`):

| Symbol | Windows | Consequence |
|---|---|---|
| `Exec` | ✅ exists | exec call sites compile (runtime check in P3) |
| `SIGINT`/`SIGTERM`/`SIGKILL` | ✅ exist | `signal.Notify` compiles (§3.5) |
| `Kill` | ❌ missing | `cmd/Suwu/use.go:148`, `pkg/xdisplay/xvfb.go:209` — P2/P3 |
| `SIGWINCH` | ❌ missing | fixed in P1 via the `pty.RepaintSignal` token (§3.2) |

Remaining work is runtime, not compile: verify on Win11 that Go's Windows
`syscall.Exec` genuinely replaces the process with inherited stdio. If it
misbehaves, fall back to spawn-and-wait + exit-code passthrough (the pattern
`tools.go` already has).

### 3.5 Signals and graceful shutdown

- `cmd/Suwu/main.go:856`: `signal.NotifyContext(..., os.Interrupt,
  syscall.SIGTERM)` — **compiles and works** (re-verified 2027-01-03): the
  Go 1.27 Windows runtime already installs a console control handler
  (`runtime/os_windows.go` `ctrlHandler`) that maps `CTRL_C_EVENT`/
  `CTRL_BREAK_EVENT` → SIGINT and `CTRL_CLOSE_EVENT`/`CTRL_LOGOFF_EVENT`/
  `CTRL_SHUTDOWN_EVENT` → SIGTERM, parking the process to give handlers a
  cleanup window. The original "SIGTERM doesn't exist; needs
  SetConsoleCtrlHandler" claim was wrong. What remains for P2/P3: the task
  scheduler stop path — `schtasks /End` terminates without a console event,
  so the Go daemon manager must rely on the PID file (§3.6/§6.2).
- `cmd/Suwu/use.go`: `syscall.Kill(pid, 0)` liveness probe + signal notify —
  same treatment (xdisplay is out anyway, §3.13).

### 3.6 Background service — no bash, no systemd

`serve_suwu.sh` (embedded, `nohup setsid`) and the systemd unit have no
Windows equivalents. Natural mapping:

- **`suwu daemon start`**: spawn `suwu.exe serve` detached
  (`DETACHED_PROCESS`/`CREATE_NEW_PROCESS_GROUP`, hidden window) with the
  existing PID-file/log conventions (`%USERPROFILE%\.suwu\suwu.pid`,
  `suwu.log`). Survives terminal close; does **not** survive logoff/reboot.
- **Autostart at logon**: per-user Task Scheduler task —
  `schtasks /Create /TN Suwu /SC ONLOGON /RL LIMITED /TR "...suwu.exe serve"`
  (no admin needed) — the same pattern the WSL plan proposes for the distro
  boot trigger (§4.8 there). `suwu service-install` becomes the cross-platform
  name for it.
- **Logs**: no `journalctl`; `suwu daemon logs` tails `suwu.log` (Go tail or
  `powershell Get-Content -Wait`).
- **`service_windows.go`** slots into the existing `service_{linux,darwin}.go`
  abstraction (`hasUserService`, `installUserService`, `userServiceRedirect`).
- A real **Windows service** (`golang.org/x/sys/windows/svc`, session 0, start
  before login) is possible but needs admin to install and changes the
  home/dir story — defer; Task Scheduler covers the user scenario.

**Implemented (P2, 2027-01-03):** `service_windows.go` (task backend) +
`daemon_windows.go` (Go daemon manager: detached spawn, PID file, 5 MiB log
rotation with `.1`/`.2` generations, env resolution via `pkg/envfile` with
the script's precedence chain, `tail -f` twin for `logs`). The task action is
`suwu.exe daemon start` — the task is a logon trigger, not the lifecycle
owner (§6.2). Stray reaping (the script's `pgrep`/`pkill -f`) is skipped:
there is no cheap twin that can tell `suwu.exe serve` from other suwu
invocations, and the PID file is authoritative.

### 3.7 Daemon stop path shells out to `kill`

`pkg/update/update.go::stopDaemonByPIDFile` runs `kill -INT/-TERM/-9 -<pid>`
(the `kill` binary, negative pid = process group). On Windows: no `kill`, no
groups. Replace with `os.FindProcess(pid).Signal(os.Kill)` /
`taskkill /PID <pid>` ladder, and make the upgrade path OS-aware
(`IsDaemonRunning` also hardcodes `~/.suwu` instead of `suwudir.DataDir()` —
worth fixing regardless).

**Implemented (P2, 2027-01-03):** PID handling split per platform —
`pid_unix.go` keeps the `kill -0`/`-INT`/`-TERM`/`-9` group ladder;
`pid_windows.go` uses `OpenProcess`+`GetExitCodeProcess` liveness and
`TerminateProcess` stop (a detached server has no console, so no signal
ever reaches it). `IsDaemonRunning`/`StopDaemon` now resolve the PID file
via `suwudir.DataDir()` (SUWU_VAR-aware) instead of hardcoded `~/.suwu`.

### 3.8 Toolchain and git path detection

- `pkg/server/git.go`: `systemToolDirs = {/opt/homebrew/bin, /usr/local/bin,
  /usr/bin, /bin}` — needs Windows equivalents (Git for Windows install dirs,
  `%ProgramFiles%\Git\cmd`, scoop/choco shims) or simply relies on the user
  PATH plus the managed `<dataDir>\bin` prepend (which is portable).
- `pkg/lsp/toolpath.go`: known-location detection for rustc/cargo/go/zig is
  Unix-shaped (`~/.cargo/bin`, `/usr/local/go`, asdf shims). Windows locations:
  `%USERPROFILE%\.cargo\bin`, `%ProgramFiles%\Go\bin`, `%USERPROFILE%\go\bin`,
  `%LOCALAPPDATA%\Microsoft\WinGet\Links`, scoop shims. The toolchain
  override store (P1/P2 of `docs/lsp_toolchain_resolution_plan.md`) already
  lets users pin paths manually — the auto-detect list just needs a Windows
  variant.

### 3.9 Shell rc blocks and PATH management

`pkg/bindir/path.go` writes managed blocks into `.bashrc`/`.zshrc`/`.profile`
with bash/zsh/posix syntax variants (`export PATH=...`, asdf shim lines).
Windows equivalent: the PowerShell **profile** (`$PROFILE` —
`Documents\WindowsPowerShell\Microsoft.PowerShell_profile.ps1` or
`Documents\PowerShell\Microsoft.PowerShell_profile.ps1`) with
`$env:PATH = "...;" + $env:PATH`. Marker-comment blocks work (PowerShell
comments use `#`). The asdf block is moot if asdf is dropped (§3.10).
`bindir.Lock` is already a no-op on `!unix` (`lock_other.go`) — two concurrent
installs could race; acceptable for v1, `LockFileEx` later if ever.

### 3.10 Tools catalog — Windows entries missing

`tools/catalog.json` carries only `linux-*`/`darwin-*` keys
(`PlatformKey(goos, goarch)` is generic, and `pkg/tools` already supports
`zip` archives — `ArchiveZip`/`extractZip` are wired — so the machinery is
ready). Per-tool upstream availability for `windows-amd64`:

| Tool | Windows build upstream? | Note |
|---|---|---|
| rg (ripgrep) | ✅ | official Windows releases |
| fzf | ✅ | |
| lazygit | ✅ | |
| bat | ✅ | |
| dua | ✅ | |
| dtui (disktree) | ❌ | corrected: latest v0.1.0 ships only `x86_64-unknown-linux-gnu` + `aarch64-apple-darwin` — **no Windows build at any version**. Exclude from the Windows catalog (§4.3). |
| oxker | ✅ **x86_64 only** | `oxker_windows_x86_64.zip` at latest v0.14.0 (= pinned); no windows-arm64 asset |
| fresh | ✅ | v0.5.13 (latest = pinned) ships `fresh-editor-{x86_64,aarch64}-pc-windows-msvc.zip` — both arches |
| pig | ✅ | verified: latest v0.9.6 (and pinned v0.9.5) ship `windows-amd64.zip` + `windows-arm64.zip` — both arches |
| herdr / herdr-core | ✅ **x86_64 only** | verified: 0.1.23 manifest has `windows-x86_64` (`herdr-core-windows-x86_64.zip`); the earlier "no build" reading was a wrong asset-name guess (`.tar.gz` vs the actual `.zip`). No arm64 build (§3.12). |
| asdf | ⚠️ | bash-based version manager; runs only under Git Bash/WSL — not native on Windows; **mise replaces it there (decision §7 Q5)** |
| **mise** (decided addition) | ✅ **both arches** | native Rust asdf replacement — verified: latest v2027.1.1 ships `windows-{x64,arm64}` as `.exe` **and** `.zip`, plus linux (tar.gz/xz) and macos (tar.gz/xz/zst) — catalog-ready on *all* platforms, not just Windows. Windows install: `winget install jdx.mise` or `irm https://mise.run/powershell \| iex`; installers are signed (minisig + sigstore). Single binary fits the catalog convention. See §4.2 item 16, §4.3. |
| witr | ❌ | Linux-only by design (`/proc` process tree); impossible without a Windows rewrite |

Each added entry needs a pinned URL + sha256 (catalog convention) and a CI
golden test. **Pin policy (decision 2027-01-02):** when adding Windows
entries, pins may be bumped to the newest upstream release — no need to keep
an old version just for parity (e.g. pig v0.9.5 → v0.9.6). Bootstrap channel
on Windows: **winget** (native on Win11) or scoop/choco for things the
catalog doesn't pin.

**Implemented (P4, 2027-01-03):** `windows-amd64` entries added for every
tool with an upstream build (rg, fzf, pig, fresh, lazygit, oxker, dua, bat,
herdr-core), plus `windows-arm64` wherever upstream ships it (all except
oxker/herdr-core — x86_64 only). **mise** added as a new tool on all six
platforms with one pin (v2027.1.1; linux uses the musl tarballs, matching
rg's musl convention). Every URL/sha256 verified against GitHub release
digests (or the npm registry / herdr manifest) and every archive layout
listed from the actual asset. Two implementation findings: (a) the catalog's
exclusive-entry-ownership rule (`conpty/conpty.dll: also owned by herdr`)
blocks shipping both the `herdr` CLI and `herdr-core` on Windows — both
zips carry Microsoft's ConPTY sidecar and the managed bin dir is shared;
decision: **herdr-core keeps the ConPTY entries** (it is what `suwu hc` /
Baikal need), the `herdr` CLI gets **no Windows entry** (install it outside
suwu's managed dir if wanted — the LookPath fallback finds it). (b) the
`platformRe` validator in both catalogs only allowed `<linux|darwin>` —
widened to include `windows`. The zls-x86 gotcha resolved itself: v0.17.1
ships a dedicated `zls-x86_64-windows.zip` (the `zls-x86` asset is 32-bit).
Pins kept at existing versions (additive only, no bumps). Golden test
extended: every Windows-shipping tool has `windows-amd64`; x86_64-only
tools must not claim `windows-arm64`; mise has all six platforms.

### 3.11 LSP catalog — all five servers have Windows builds (verified)

`lsp/catalog.json` (5 servers) carries only `linux-*`/`darwin-*` keys, but
every server publishes Windows binaries **at the pinned versions, both
arches** — verified against GitHub/npm 2027-01-02:

| Server | Pinned version | Windows | Assets |
|---|---|---|---|
| rust-analyzer | 2026-12-28 | ✅ x64 + arm64 | `rust-analyzer-{x86_64,aarch64}-pc-windows-msvc.zip` (also i686 + VSIX) |
| ty | 1.5.0 | ✅ x64 + arm64 | `ty-{x86_64,aarch64}-pc-windows-msvc.zip` (also i686); release tag is `1.5.0` — **no `v` prefix** |
| tsrs | 7.1.0 | ✅ x64 + arm64 | npm platform packages `@tsrs/win32-{x64,arm64}` (tgz carries `tsrs.exe` + `tsgo.exe`, verified 22 MB x64 tarball); the catalog already handles npm tarballs — the existing linux entry *is* npm. npm latest is 7.1.2; bumpable per the §3.10 pin policy |
| rs-gopls | v0.1.4 | ✅ x64 + arm64 | `rs-gopls-{x86_64,aarch64}-pc-windows-msvc-v0.1.4.zip` |
| zls | 0.17.1 | ✅ x64 + arm64 | `zls-{x86,aarch64}-windows.zip` (minisig-signed); tag `0.17.1` — **no `v` prefix**. Gotcha: v0.13.0 shipped *both* `zls-x86` and `zls-x86_64` variants — confirm `zls-x86-windows.zip` is x86_64 during implementation |

Same catalog machinery and pinning discipline as the tools catalog. Unlike
§3.10 there is no archive-format gap here (zips/tgz, and npm tarballs are
already a pinned mechanism). Consequence for §7 Q2: **LSP arm64 coverage is
complete** — the only arm64 gaps on Windows are herdr-core (§3.12) and
oxker (§3.10).

**Implemented (P4, 2027-01-03):** `windows-amd64` + `windows-arm64` entries
added for all five servers at the pinned versions (tsrs via the npm
`@tsrs/win32-{x64,arm64}` tarballs at 7.1.0 — not bumped to 7.1.2; the
additions stay additive). zls uses the dedicated `zls-x86_64-windows.zip`
(the `zls-x86` asset is 32-bit). The LSP installer needed one change: the
`binPath` lookup falls back to `<bin>.exe` on Windows (the catalog's `bin`
field stays extensionless; the Windows zips ship `rust-analyzer.exe` and
friends, the npm packages `tsrs.exe`).

### 3.12 herdr-core → Baikal tile and `suwu hc`: available, x86_64 only

The Baikal tile and `suwu hc` run the managed `herdr-core` binary
(`pkg/herdr/bin.go`, embedded per-release via `-tags hcbin`, fetched by
`scripts/fetch-herdr-core.sh` from `releases.herdr.dev`). **Correction to an
earlier revision of this plan:** Windows builds *do* exist — the earlier
404s came from guessing `.tar.gz` asset names; the real Windows asset is a
**zip**. Verified against the live release server (2027-01-02):

- `releases.herdr.dev/core/latest.json` (and `/core/0.1.23/manifest.json`,
  the version suwu pins) list `targets.windows-x86_64`:
  `herdr-core-windows-x86_64.zip` + sha256.
- Upstream ships `install.ps1`: `powershell -c "irm
  https://releases.herdr.dev/core/install.ps1 | iex"` installs to
  `%LOCALAPPDATA%\Programs\herdr-core` (`herdr-core.exe` +
  `conpty\conpty.dll` — Microsoft's ConPTY beside it, the same mechanism
  suwu's own ConPTY backend would use), adds it to PATH, no admin needed;
  updates swap the planned way (`hc update --from`) so running terminals
  keep running.
- **x86_64 only** — the installer hard-fails on any other arch ("no build
  for … Windows yet (x64 only)"). `windows-arm64` has no herdr-core, so
  Baikal/`suwu hc` are amd64-only features.
- Upstream caveats to inherit: templates and quoted shell commands need
  `sh` on PATH (Git for Windows provides it); herdr-core's *own* default
  shell on Windows is "PowerShell 7 if available, else Windows PowerShell"
  (its internal choice — suwu terminal sessions stay pwsh-only, §3.3);
  process cleanup uses job objects; config lives at
  `%APPDATA%\herdr-core\config.toml`; on Windows it uses the user+system
  environment including PATH.

Suwu-side work to unblock (all mechanical):

1. `tools/catalog.json`: add `herdr-core` (and `herdr`, if it gains a build)
   `windows-amd64` entries — `"archive": "zip"` is already supported by
   `pkg/tools` (`ArchiveZip`/`extractZip`), so this is data-only.
2. The herdr-specific embed path needs zip awareness: `fetch-herdr-core.sh`
   currently fetches/verifies and writes `herdr-core.tar.gz`, and
   `pkg/herdr/bin.go` extracts with `archive/tar` + `compress/gzip`. Either
   teach both about zip or have the fetch script repackage; pick one during
   implementation.
3. `release.yml`: the fetch step runs for every matrix target, so adding
   `windows-amd64` works *once* the catalog entry and zip handling exist —
   no longer a CI-breaker, just sequencing.

The WSL-delegation idea from an earlier revision is dropped (unnecessary —
and contrary to the no-WSL scope decision).

**Implemented (P4, 2027-01-03):** (1) catalog: `herdr-core` `windows-amd64`
entry with the ConPTY sidecar entries (`herdr-core.exe`,
`conpty/conpty.dll`, `conpty/x64/OpenConsole.exe`; the zip also carries
LICENSE/THIRD-PARTY-NOTICES, which the entries deliberately skip) —
`pkg/tools`' zip support made it data-only as predicted. (2) embed path:
`fetch-herdr-core.sh` is zip-aware — it downloads and checksum-verifies the
zip, then repackages it into the same `herdr-core.tar.gz` name (member
layout preserved, `.exe` 0755 / rest 0644, mtimes zeroed); tested against
the live release server for both the zip and tar.gz paths. `pkg/herdr/bin.go`:
`installFromTarball`/`readTarballEntry` replaced by `installRelease`, which
detects zip vs tar.gz by magic bytes (the download-fallback path gets the
zip straight from the catalog URL), extracts the platform's declared file
set (Windows adds the ConPTY sidecar), and writes atomically; `managedPath`
uses `herdr-core.exe` on Windows. (3) `release.yml`: untouched — adding the
`windows-amd64` matrix target is P5 and is now unblocked.

### 3.13 X display tile (`pkg/xdisplay`, `suwu use`) — impossible

Xorg + xdotool + picom over `jezek/xgb` (X11). There is no X server on
Windows; this is not portable, only replaceable. A future "screen capture"
tile could use the Windows Graphics Capture API, but that is a new feature,
not a port. v1: hide the tile, make `suwu use` say so, keep the existing
dependency-error degradation. (Under WSL, WSLg provides `:0` — that's the WSL
plan's territory.)

### 3.14 suwu-max — out of scope for Windows (decision 2027-01-02)

`scripts/build-max.sh` is explicitly Linux-only; the bootstrap uses
`syscall.Exec` and writes `<home>/.local/bin/suwu`. **Decision: no suwu-max
for Windows** — not worth a separate packaging project (self-extracting
`.exe`, `%LOCALAPPDATA%\Programs\suwu`). Windows users install via
`install.ps1` (§3.15) instead.

### 3.15 Installer and distribution

- `install.sh` is POSIX `sh`. Windows needs **`install.ps1`** (PowerShell):
  download `suwu-<ver>-windows-<arch>.zip`, extract to
  `%USERPROFILE%\.local\bin` (or `%LOCALAPPDATA%\Programs\suwu`), add to user
  PATH via `[Environment]::SetEnvironmentVariable(..., "User")`, then run
  `suwu onboard`. Keep the one-line shape:
  `irm https://.../install.ps1 | iex`.
- **Artifact format: zip for Windows** — both precedents in this ecosystem
  agree: PiG ships `pig-<ver>-windows-{amd64,arm64}.zip`, herdr-core ships
  `herdr-core-windows-x86_64.zip`. `tar.exe` (System32, Win10 1803+) opens
  zips, and Go's `archive/zip` is stdlib — no reason to fight tar.gz on
  Windows. `pkg/tools` already extracts zip (§3.10).
- **pwsh prerequisite check (§3.3):** `install.ps1` verifies `pwsh.exe` is on
  PATH before installing suwu; when missing, offer `winget install
  Microsoft.PowerShell` (prompt, never silent) or print the MSI URL and stop.
- **SmartScreen**: an unsigned `.exe` downloaded from the internet triggers a
  warning. v1: document right-click → Properties → Unblock (and note that
  `curl`/PowerShell downloads are *not* Mark-of-the-Web quarantined the way
  browser downloads are). Future: a code-signing certificate.
- **Firewall**: binding loopback-only triggers no prompt; `HOST=auto`/
  `0.0.0.0` triggers the Windows Defender Firewall dialog on first run.
  Document it; never auto-add firewall rules (§ out of scope, mirrors the WSL
  plan's stance).
- winget manifest / scoop bucket: nice second channels, later.
- **Precedent — PiG on Windows** (researched 2027-01-02): PiG ships
  `windows-amd64` *and* `windows-arm64` zips on GitHub Releases, plus npm
  platform packages (`@pi-in-go/pig-<os>-<cpu>` covering Windows x64/arm64),
  a signed `update.json` manifest (sha256 + url per platform), and full
  supply-chain artifacts per release (sigstore signatures, CycloneDX/SPDX
  SBOMs, grype reports, license CSVs). Their install docs position Windows as
  a **preview** — the same staging this plan uses. Their terminal matrix
  confirms Windows Terminal: true color yes, hyperlinks yes, images no.

**Implemented (P5, 2027-01-03):** `install.ps1` (repo root, beside
`install.sh`) — PowerShell 5.1-compatible (it also runs when invoked from
Windows PowerShell via `irm | iex`): checks `pwsh` first and offers
`winget install Microsoft.PowerShell` (prompt only, never silent), detects
arch from `$env:PROCESSOR_ARCHITECTURE`, fetches the latest release via the
GitHub API (same shape as `install.sh`, incl. `GITHUB_TOKEN` support),
extracts `suwu.exe` to `%USERPROFILE%\.local\bin` (`SUWU_INSTALL_DIR`
override), adds it to the user PATH via
`[Environment]::SetEnvironmentVariable(..., "User")`, prints the SmartScreen
unblock hint, and runs `suwu onboard` when interactive. Release matrix:
`windows-amd64` entry — cross-compiled from ubuntu-latest (`CGO_ENABLED=0`
already in use; the herdr-core fetch step works for the Windows target as-is
thanks to the P4 zip repack), packaged as
`suwu-X.Y.Z-windows-amd64.zip` (`suwu.exe` + LICENSE), upload globs widened.
CI: a `windows` job on `windows-latest` — frontend build (needed for the
`pkg/assets/web` embed), `go build ./...`, `go vet ./...` (test compilation
included), and a portable test subset (`winname`, `envfile`, `certs`,
`auth`, `db`, `bindir`); the full suite has Unix-shaped tests, and Windows
runtime behaviour is covered by the §6.7 hardware checklist. Docs: README
Windows install section + website install line (pwsh 7 prerequisite,
SmartScreen, firewall private-network prompt, local CA import via
certmgr.msc). winget/scoop manifests stay deferred (§7 Q7).

### 3.16 Upgrade edge cases on Windows

- Rename-based replace works (running exe can be renamed); `os.Chmod` is a
  no-op (fine); tar.gz extraction is pure Go (fine).
- `os.Remove(backupPath)` deletes the *previous* `.bak` — if that file is the
  currently running image (two upgrades without a restart), the delete fails
  with a sharing violation. Non-fatal in practice (next upgrade after restart
  cleans it), but should be tolerated explicitly.
- `StopDaemon`/`StartDaemon` re-exec/kill paths are §3.6/§3.7 work.
- Release asset naming: `suwu-<ver>-windows-amd64.zip` (zip per the §3.15
  format decision); `FindAsset` is already `runtime.GOOS`-generic.

**Status (P2):** rename-based replace, pure-Go extraction and `FindAsset`
carry over unchanged. The backup-delete concern is already tolerated
(`_ = os.Remove`) and now carries a comment documenting the Windows
sharing-violation case. `StopDaemon`/`StartDaemon` are OS-aware (§3.7);
`StartDaemon` re-execs `suwu daemon start`, which is the Go daemon manager
on Windows.

### 3.17 Notification socket (`suwu send`, `pkg/notify`)

File-based AF_UNIX at `%USERPROFILE%\.suwu\suwu.sock`. Go supports AF_UNIX on
Windows 10 1803+ — **verify on a real machine** (path length/`\\?\` handling,
unlink semantics; the notify package's stale-socket logic from db719a2 needs
re-testing there). Clients: `suwu send` itself is fine; from PowerShell, PS7
(.NET `Socket(AddressFamily.Unix)`) works, PS5.1 does not — document or ship
a tiny `suwu send --tcp` loopback option later.

### 3.18 Windows filesystem semantics

- **Case-insensitivity**: data dirs, cert filenames, extension ids are all
  lowercase-consistent today; keep it that way (a lint/test would help).
- **Reserved names** (`CON`, `NUL`, `COM1`…): Dropbox/SFTP/`suwu install`
  uploads should reject them — `pkg/install` already strips `__MACOSX`/
  `.DS_Store` "Finder or Windows round-trip" noise; add a reserved-name guard
  while there.
- **Symlinks** need Developer Mode/admin; Folder Sync already refuses to
  follow them. `suwu install` archives with symlinks should reject or skip.
- **File locking**: Dropbox/SFTP writes over open files behave differently
  (sharing violations); the tiles should surface the Windows error text
  rather than a generic failure.
- **Long paths** (>260 chars): Go mostly handles it; note the manifest option
  if users hit `MAX_PATH`.

**Status (P3, 2027-01-03):**

- **Symlinks:** already guarded — `isRegularZipEntry` rejects symlinked zip
  entries and `Stage.verify` rejects symlinks in the staged tree, both with
  honest errors. Nothing to add.
- **Reserved names:** new `pkg/winname` — `Guard` rejects reserved device
  base names (CON/PRN/AUX/NUL, COM1–9, LPT1–9; case-insensitive, extension
  ignored) and segments with trailing dots/spaces; no-op on non-Windows
  hosts (these are Windows FS semantics, not general hygiene). Applied to
  both upload handlers (Files + Dropbox tiles), `pkg/install`'s
  `FromArchive` members and `Stage.verify`. `handleSftpUpload` is
  deliberately NOT guarded — it writes to a *remote* SFTP session whose FS
  is not necessarily Windows.
- **Error surfacing:** already fine — `handleFileUpload` and the Dropbox
  upload return `err.Error()` ("failed to create/write file: …"), so
  sharing-violation text reaches the tile.
- **Long paths:** note only; no code change.

### 3.19 Encoding and terminal ergonomics

- pwsh 7 defaults to UTF-8 under Windows Terminal; the residual risk is
  running inside legacy conhost with a non-UTF-8 system code page. Since suwu
  controls the spawn, a `-NoExit -Command "[Console]::OutputEncoding=[Text.Encoding]::UTF8"`
  launch (or a managed profile line) is available if a host is detected that
  needs it — decide during implementation, not before.
- ConPTY + libghostty-vt: verify the VT stream (sixel/graphics requests are
  already out; mouse, alt-screen, truecolor are in scope).

**Decision (P3, 2027-01-03):** no UTF-8 launch wrapper for now. Windows
Terminal + pwsh 7 (UTF-8 by default) is the baseline host; adding
`-Command "[Console]::OutputEncoding=…"` to every spawn adds complexity for
a legacy-conhost scenario that has not been observed. Revisit if a user hits
it.

### 3.20 What is *not* a gap

- Frontend/web UI: browser-side, unchanged.
- `suwu install` (extensions/backgrounds zips): pure Go archive handling.
- `suwu static-serve`, `suwu background`, backups, diagnostics (pprof/heap —
  pure Go), `suwu forward` (net-based; only the port *lister* needs a
  `forward_ports_windows.go` via `netstat -ano` or `GetExtendedTcpTable`).
- `suwu agent`, `suwu gq`, `suwu ext-run`, `suwu install-to`, auth/sessions,
  certs (`/ca.crt` download + Windows cert import is the same manual step as
  the WSL case).

### 3.21 Onboarding flow on native Windows — step by step

Traced against `cmd/Suwu/onboard.go` (1250 lines). **Compile state first**:
`suwu onboard` cannot build for Windows today — and the failure is *masked*:
`GOOS=windows go build ./cmd/Suwu` stops at `pkg/pty`/`pkg/xdisplay`, hiding
the next layer: `hasUserService`/`installUserService`/`startUserService` are
defined only in `service_linux.go`/`service_darwin.go` — there is **no
`service_windows.go`**, so `cmd/Suwu` itself fails to compile once the pty
packages are fixed (`suwu service-install` → `installUserService()`,
`main.go:1086`, hits the same wall). The WSL plan's service abstraction work
(§4.3 there: `serviceBackend` field, `systemdBooted()`/`systemdUsable()`) is
the prerequisite; §3.6 below is the Windows backend.

With that in place, phase by phase:

| Phase | What it does | Windows verdict |
|---|---|---|
| Preflight (`printOnboardPreflight`) | stats config/auth/certs under the data dir; prints service availability | ✅ works (`%USERPROFILE%\.suwu`). The `hasSystemctl()` line prints "systemd is not available" — harmless noise; reword for Windows and add the pwsh prerequisite check (§3.3) |
| Collect — profile/server/auth/TLS | huh forms; mode/ports/hosts; password (`crypto/rand` + SHA-256); `certs.DetectHosts()` (localhost + `net.Interfaces`) | ✅ all pure Go/input; huh/bubbletea are Windows-native |
| Collect — runtime (`collectOnboardRuntime`) | data-dir choice + service prompts | ⚠️ adapt: the `/var/log/suwu` option is POSIX-only (on Windows it becomes `\var\log\suwu` on the current drive) — needs Windows-appropriate options; the service prompts are gated on `hasSystemctl()`, so on Windows they **never appear** and `installService`/`startService` stay false |
| Review | plan summary + confirm | ✅ pure TUI |
| Execute 1/5 — Preparing configuration | `MkdirAll` dirs, env backup, template write | ✅ pure file ops (permission bits are no-ops on Windows — §3.18) |
| Execute 2/5 — TLS certificate | `generateCerts` (local CA + leaf, pure Go x509) | ✅ works; browser cert import stays the same manual step |
| Execute 3/5 — Writing server configuration | `upsertEnv`, legacy-key removal, `os.Setenv` | ✅ pure file ops |
| Execute 4/5 — Background service | `hasUserService()`-gated systemd install/start | ❌ today: prints "skipped by user" — **misleading**, the user was never asked. After §3.6: opt-in Task Scheduler task (logon autostart), with an honest prompt |
| Execute 5/5 — Verifying setup | auth-hash + TLS-pair + varDir checks, then `systemctlUser("is-active", …)` when `startService` | ⚠️ first three ✅ pure; the systemctl call is the **WSL-trap pattern** (WSL plan §3.3) — a latent hard-fail if `startService` ever becomes true without a real service backend. Must gate on the service abstraction, not on the OS |
| Completion output | URL + hints | ✅ `displayOnboardHost` already maps `auto`/`0.0.0.0`/`::` → `localhost`. ❌ the hints `suwu daemon status/logs` are broken until the Go daemon manager lands — the no-systemd fallback is the **embedded bash script** (`daemon.go`), and there is no bash on Windows; `suwu service install` is likewise undefined until `service_windows.go` exists |
| `--tools` section | catalog tools + manual steps | ⚠️ no `windows-*` catalog entries yet (§3.10) — tools print as manual steps until entries land |

**Net:** 3 of the 5 execute steps are pure Go and work unchanged; the whole
collection/review TUI works. The adaptation surface is exactly the service
story (prompts, step 4, verify gating, daemon hints) — the same §3.6 work the
CLI inventory already counts under `suwu onboard` = Adapt.

**Adaptation surface implemented (P2, 2027-01-03):** service prompts gated
on `hasUserServiceBackend()` with per-platform `userServicePrompt()` wording
(honest about what each backend does — the Windows task starts at logon, no
crash-restart claim); preflight is backend-neutral (`userServiceNoun()`) +
adds the pwsh prerequisite check; the `/var/log/suwu` option is hidden on
Windows; step 4's skip message distinguishes "skipped by user" from "no
background service backend"; verify gates on `userServiceActive()` per
platform instead of the raw `systemctl` call; the completion hints work once
the Go daemon manager and task backend exist.

**Discovered bug (linux, NOT fixed — kept out of P2 scope):** execute step 4
gates the install on `hasUserService()`, which on linux carries *installed*
semantics (`hasSystemdUserService` — the unit file exists). On a fresh
machine the unit file does not exist yet, so a fresh linux onboard silently
skips the service install the user just approved. One-line fix once agreed:
gate step 4 on `hasUserServiceBackend()` (the hook P2 added). Windows is not
affected (its `hasUserService` is "backend available" semantics).

---

## 4. Feature inventory — keep / adapt / impossible

### 4.1 Keep unchanged (verified platform-agnostic)

Web terminal UI, VT emulation (libghostty-vt WASM), extensions + `suwu gq` +
`ext-run` (QuickJS WASM), DB Browser (pure-Go drivers), Dropbox tile, SFTP
tile, Folder Sync, code editor + file tree, diff viewer, static serve, auth &
sessions & mobile view, note editor + TODO.md board, settings backup,
diagnostics/pprof, `suwu install-to` (SSH), `suwu agent` skills, WebGPU
backgrounds, `suwu forward` mechanics, TLS/certs/gencerts, onboarding wizard
TUI (huh/bubbletea are Windows-native), `suwu upgrade` *mechanics* (rename
replace), release asset lookup (`FindAsset`).

### 4.2 Adapt (porting work, ordered by risk)

| # | Area | Work |
|---|---|---|
| 1 | PTY sessions | `pkg/pty` Windows backend on `xpty`/ConPTY + `WaitProcess`; pwsh-only shell resolver with actionable missing-pwsh error (§3.3); no signals |
| 2 | Session state | `foreground_windows.go` stub (darwin parity); optional OSC 7 CWD restore phase (§3.2) |
| 3 | Service/daemon | `service_windows.go`: detached `serve` + PID file; `schtasks` onlogon task; log tail; `service-install` rename stays (§3.6) |
| 4 | Upgrade/stop | OS-aware `stopDaemonByPIDFile`, tolerate `.bak` sharing violation (§3.7, §3.16) |
| 5 | CLI exec passthrough | `syscall.Exec` compiles on Windows (Go 1.27, §3.4); runtime check in P3 |
| 6 | Shutdown signals | `os.Interrupt` + console ctrl handler; drop SIGTERM on Windows (§3.5) |
| 7 | Tools catalog | `windows-amd64` entries with pins for rg/fzf/lazygit/bat/dua/fresh/oxker/herdr-core/pig (zip — `pkg/tools` already supports `ArchiveZip`); `windows-arm64` where upstream ships it (pig, fresh verified; rest per §7 Q2). Pins may bump to newest upstream (§3.10). dtui excluded — no Windows build (§3.10) |
| 8 | LSP catalog | `windows-amd64` + `windows-arm64` entries for all five servers — every one has a Windows build at the pinned version, both arches (§3.11); plus Windows toolchain detection paths (§3.8) |
| 9 | PATH/rc blocks | PowerShell profile variant of `bindir/path.go` blocks (§3.9) |
| 10 | Installer | `install.ps1` + SmartScreen/firewall docs; release matrix + CI windows job (§3.15) |
| 11 | Port lister | `forward_ports_windows.go` (§3.20) |
| 12 | Notify socket | verify AF_UNIX behavior; PS7 client docs (§3.17) |
| 13 | FS guards | reserved names in install/dropbox; symlink rejection (§3.18) |
| 14 | git paths | Windows-aware `systemToolDirs` or rely on PATH + managed bin (§3.8) |
| 15 | herdr embed path | zip-aware `fetch-herdr-core.sh` + `pkg/herdr/bin.go` for the Windows asset; document the Git-for-Windows `sh` requirement (§3.12) |
| 16 | mise integration (decided, §7 Q5) | add `mise` to `tools/catalog.json` (all platforms — one pin serves linux/macos/windows); teach `pkg/tools/manual.go` (shims search: currently `~/.asdf/shims` + `$ASDF_DATA_DIR/shims`) and `pkg/server/git.go` (`userToolDirs`) about mise's shims dir alongside asdf's; `pkg/maxbundle/cli.go`'s git-on-PATH check carries over (mise's git backend also needs git). Shell activation: PATH-based shims work under pwsh with no hook, same as asdf (§3.10) |

### 4.3 Impossible / degrade (hide, don't emulate)

| Feature | Verdict |
|---|---|
| X display tile (`pkg/xdisplay`, `suwu use`) | **Impossible** (X11). Hide the tile; clear CLI message. Future: a Windows Graphics Capture tile as a *new* feature. |
| `witr` tool (process tree/ports) | **Impossible** as written (`/proc`). Drop from the Windows catalog; a Win32 reimplementation (Toolhelp/WMI) is a separate tool project. |
| `asdf` integration | **Not native** (bash) — **mise is the decided Windows replacement** (§7 Q5, §3.10): native Rust binary, both arches, winget/PowerShell installer. asdf stays in the linux/darwin catalog for v1; migrating those platforms to mise too is possible later, out of scope. |
| `dtui` tool (disktree) | **No Windows build upstream** (latest v0.1.0 is linux/darwin-arm64 only). Exclude from the Windows catalog; `dua` covers disk usage there (§3.10). |
| herdr-core on `windows-arm64` | **No upstream arm64 build** (x86_64 only). Baikal/`suwu hc` are amd64-only; hide the tile with a clear message on arm64 (§3.12). |
| SIGWINCH repaint hack | **Not applicable.** Skip on Windows; rely on the server-side VT mirror for repaints (§3.2). |
| `journalctl` logs | **Not applicable.** Tail `suwu.log` (§3.6). |
| POSIX process groups / signals semantics | **Not applicable.** Console control events + process kill only (§3.5). |
| suwu-max single file | **Excluded from Windows** (decision 2027-01-02, §3.14). |
| Start-before-login (service/ONSTART) | Same limit as everywhere else without admin; onlogon task covers the user scenario (§3.6). |
| Abstract unix sockets | Not needed (file-based only) (§3.17). |

### 4.4 Bonus the native port enables (not in WSL)

- **UNC file access**: code explorer / Folder Sync / Dropbox can browse
  `\\wsl$\Ubuntu\home\...` natively (Win32 handles UNC paths), so a native
  server can edit WSL distro files without a WSL-side server.
- **Windows-native integrations**: Task Scheduler service, Windows clipboard
  via the browser (already works on localhost), WinGet packages.

(Removed from an earlier revision: hybrid WSL *shells* — `wsl.exe` as a
session shell — rejected by the 2027-01-02 scope decision, §3.3.)

### 4.5 Shell experience parity — pwsh 7 only

**Decision (2027-01-02): `pwsh.exe` is the only supported shell** — no
`powershell.exe`/`cmd.exe` fallback, no shell picker, no WSL shells. This
removes the per-shell variability entirely; the parity question reduces to
"how close is pwsh 7 in ConPTY to bash/zsh in a Linux PTY?"

**Verdict: near-identical for day-to-day use.** The remaining gaps are
platform-wide (§3.2/§3.5) — they would apply to any Windows shell and are
the honest cost of the port, not a consequence of this choice.

**Identical:**

- Rendering and input: libghostty-vt mirror + xterm.js, key chords, soft
  input, copy/paste, resize, tabs/spaces — all browser/server-side.
- Ctrl+C for interactive apps (ConPTY turns the `^C` byte into a
  `CTRL_C_EVENT` for the console process).
- UTF-8 by default (pwsh 7 + Windows Terminal); PSReadLine completion and
  history are on par with bash/zsh for interactive use.
- Terminal title and agent announcements (OSC 0/2, OSC 7501) pass through
  ConPTY unchanged, and their consumer (herdr-core → Baikal) has a verified
  Windows x86_64 build (§3.12) — so the agent pill works on amd64 (arm64 is
  the exception, §4.3).
- PATH/tooling inside suwu sessions: the server spawns the shell with the
  managed `<dataDir>\bin` prepended to the child environment — no rc file
  needed; rg/fzf/bat/lazygit/git work through the Windows catalog entries
  (§3.10).
- The user's own shell config: interactive pwsh loads `$PROFILE`
  automatically (suwu spawns without `-NoProfile`).

**What differs (the platform gaps, §3.2/§3.5):**

1. **CWD display/restore** — no `/proc` equivalent; the session state the
   WS pong carries (`pkg/server/websocket.go`) comes back empty (the
   `GetSessionState` stub, `foreground_darwin.go` pattern), so the tile shows
   no cwd and refresh doesn't restore it. **pwsh can recover it — functionally
   equivalent, different mechanism:** a managed profile block (§3.9 machinery
   already exists; suwu spawns without `-NoProfile`) injects an **OSC 7 prompt
   hook** that emits `ESC]7;file:///C:/...` whenever the prompt draws — the
   standard shell-integration directory tracking iTerm2/Ghostty/WezTerm/Kitty
   use on every platform. The server parses OSC 7 from the PTY stream, the
   state carries the cwd, and the browser's `?cwd=` reconnect
   (`websocket.go`) restores it. Honest deltas vs `/proc`: the cwd updates at
   prompt time (a running TUI shows its launch dir — same as `/proc` reads the
   *shell's* cwd, so effectively identical), and the hook must chain onto the
   user's existing prompt function. A deeper Windows-native option exists
   (read the process PEB's `CurrentDirectory` via `NtQueryInformationProcess`)
   but is fragile internals — not worth it against the standard OSC 7 path.
   v1 per §7 Q4: degrade (macOS parity); OSC 7 is the recorded recovery path.
2. **Mouse for TUIs** — with foreground detection unavailable, mouse
   reports are always stripped at the PTY boundary
   (`pkg/session/session.go` `Client.Write`: `GetSessionState` returns empty
   foreground → `StripMouseReports`), so vim/htop/less in mouse mode lose
   mouse input. macOS has the **same** degradation today (`foreground_darwin.go`
   is a stub). A VT-mirror-based fix would gate stripping on "did the app on
   screen enable mouse reporting?" instead of "which process is foreground?":
   vim emits `DECSET ?1000h/?1002h/?1003h/?1006h` and `?1000l` on exit, and
   libghostty-vt parses/tracks those modes internally — but suwu's current Go
   wrapper (`pkg/vt`) only exposes new/set/resize/vt_write/formatter, so the
   work is exposing the mode state (or a lightweight DECSET scan of the
   already-relayed stream). This fixes Windows **and** gives macOS mouse
   support it lacks today. Residual edge: an app SIGKILLed without emitting
   `?1000l` leaves the mirror thinking mouse mode is on — exactly the case
   Linux's `/proc` gate catches, so on Linux the two signals are complementary,
   not substitutes.
3. **Repaint on refresh** — the SIGWINCH hack is a no-op; after a browser
   `term.reset` a foreground TUI may stay blank until its next output.
   Mitigation: resize the ConPTY to the same size (resize events wake
   console apps), or accept.
4. **Job control / signals** — no process groups, `fg`/`bg`, `%1`, or POSIX
   signals; `&` backgrounding differs. Interactive Ctrl+C works;
   shell-script-style workflows do not translate.
5. **Shell language** — bash/zsh idioms, `.bashrc` aliases and POSIX scripts
   do not carry over; suwu's managed profile blocks (§3.9) are the Windows
   counterpart of rc integration. Inherent to Windows, not a suwu
   regression.

**Cost of the simplification:** a user without pwsh 7 installed gets a hard
stop ("install PowerShell 7") instead of a degraded session — intentional,
and `install.ps1` checks the prerequisite up front (§3.15).

**Bottom line:** with pwsh 7 as the only shell, day-to-day use (typing,
running tools, copy/paste, multi-tab) feels the same. The gaps — cwd
display, mouse TUIs, the repaint trick — each have a known mitigation (OSC 7
hook, VT-mirror mouse state, ConPTY resize) that can land as follow-up
phases.

### 4.6 CLI command inventory — all 27 subcommands

Every `suwu` subcommand and its Windows status. The notify-based commands
are thin clients that dial the notify socket (`pkg/notify`: `net.Dial("unix",
…)`); their only platform dependency is AF_UNIX on Windows (§3.17) — the
client code itself is platform-neutral (`filepath`, `--sock`).

**Notify-based clients** (need a running server)

| Command | What it does | Status |
|---|---|---|
| `suwu code <path[:ranges]>` | Code Explorer tile, files + line-range highlights | **Keep** — verified drive-letter safe: `parseCodeSpec` only treats a colon suffix whose text *starts with a digit* as ranges, so `C:\repo\file.ts` folds back to the path and `C:\file.ts:10-20` parses correctly |
| `suwu send [msg]` | Notification panel (arg or stdin) | Keep (AF_UNIX §3.17) |
| `suwu open <path>` | Open file/dir in the running session | Keep |
| `suwu diff <f1> <f2>` | Side-by-side diff tile | Keep |
| `suwu gitgraph <dir>` | Git graph tile (client is notify; graph rendering is server-side) | Keep (git on PATH, §3.8) |
| `suwu static-serve <dir>` (+ `--list/--pause/--resume/--remove`) | Static Browser tile | Keep |
| `suwu forward <port> [host] <port>` | TCP/UDP forwarding through the server | **Adapt** — client keeps; the server-side port *lister* needs `forward_ports_windows.go` (§3.2) |
| `suwu use <cmd>` | Run a command on an X display | **Impossible** — X11 (§4.3); hide with a clear message |

**Server lifecycle & service**

| Command | Status | Notes |
|---|---|---|
| `suwu serve` | Keep | Pure Go (TLS, bind, env files); HOST/firewall dialog documented (§3.15) |
| `suwu daemon start/stop/restart/status/logs` | **Adapt** | No systemd: embedded-script mode → Windows process control; `logs` tails `suwu.log` (§3.6); stop cannot shell out `kill -INT -<pid>` (§3.16) |
| `suwu daemon install/uninstall` | **Adapt** | Task Scheduler task, opt-in (§3.6) |
| `suwu service-install` | **Adapt** | Same scheduled-task path (§3.4) |
| `suwu gencerts` | Keep | Pure-Go CA + leaf; writes `<dataDir>\cert` |
| `suwu onboard` | **Adapt** | TUI fine (huh/bubbletea); preflight adds the pwsh check (§3.3), drops systemd expectations, notes the firewall dialog; full step-by-step in §3.21 |
| `suwu change-password` | Keep | Pure |
| `suwu upgrade` | **Adapt** | Windows zip asset (§3.15); daemon stop/restart hooks need Windows process control (§3.16) |
| `suwu install-to <host>` | Keep | SSH-based; remote-side requirements are the remote's problem |

**Tools, agents, extensions**

| Command | Status | Notes |
|---|---|---|
| `suwu install` | Keep once entries exist | `windows-*` catalog entries (§3.10, §3.11) |
| `suwu tools …` | Keep once entries exist | Managed bin in `<dataDir>\bin` (§3.9) |
| `suwu exec <tool>` | Keep | Runs the managed copy from `<dataDir>\bin` — pure path logic |
| `suwu ext-run` | Keep | QuickJS WASM |
| `suwu gq <script.js>` | Keep | QuickJS + git on PATH (§3.8) |
| `suwu hc` | **Adapt** | amd64-only (§3.12); `syscall.Exec` compiles (Go 1.27) — runtime check in P3; embedded herdr-core zip |
| `suwu agent` | **Adapt** | Agent detection needs Windows config-dir locations; skill installation is file ops |
| `suwu background` | Keep | Server-side |
| `suwu auth` | Keep | Pure |
| `suwu help`, `suwu version` | Keep | Pure |

**Tally: 19 keep, 7 adapt, 1 impossible** of 27 subcommands. The one
cross-cutting dependency for the whole notify family is AF_UNIX (§3.17) —
worth a real-machine spike before the port is greenlit; if AF_UNIX proves
unreliable, the fallback (loopback TCP or named pipe) is contained inside
`pkg/notify` and touches none of the command code.

---

## 5. PowerShell's role ("employ PowerShell")

1. **Terminal shell**: `pwsh.exe` only (§3.3) — the single decision point;
   a missing pwsh is an actionable error, not a fallback. (A per-session
   shell picker was considered and dropped for simplicity.) Ecosystem
   precedent: PiG likewise refuses to assume bash on Windows and ships a
   dedicated `powershell` tool alongside its Unix tools.
2. **Installer**: `install.ps1` (§3.15) — the Windows counterpart of
   `install.sh`, kept to the same one-line `irm | iex` shape.
3. **Service & autostart**: Task Scheduler via `schtasks` (or
   `Register-ScheduledTask` from the onboarding prompt), logs via
   `Get-Content -Wait` (§3.6).
4. **Client glue**: `suwu send` from PS7 over AF_UNIX; firewall/portproxy
   recipes printed as PowerShell snippets (never auto-run — same stance as
   the WSL plan §8).
5. **Onboarding** stays the Go TUI (runs in any Windows terminal); PowerShell
   is not required to install or configure.

---

## 6. Design sketch (research level — a full plan follows if greenlit)

### 6.1 PTY

`pkg/pty`: keep the `Session` API (`StartWithCWD`, `Read`, `Write`, `Resize`,
`Kill`, `Wait`, `Pid`); add `session_windows.go` on `xpty.NewPty` +
`xpty.WaitProcess`; `foreground_windows.go` stub mirroring darwin.
`pkg/session` keeps its current shape; the SIGWINCH call site gets a
`SignalForeground` no-op on Windows — note the call site passes
`syscall.SIGWINCH`, which is **undefined on Windows** (verified via
`go doc`), so the constant itself needs a platform-neutral token (a
`sigWinch` var per GOOS) or a no-arg repaint method.

### 6.2 Service (refined during P2 implementation)

`cmd/Suwu/service_windows.go` implements the service abstraction on top of a
per-user Task Scheduler task (`schtasks /Create /TN Suwu /SC ONLOGON /RL
LIMITED`, no admin). One refinement over the original sketch: **the task is
a logon trigger, not the lifecycle owner.** Its action is `suwu.exe daemon
start` — the Go daemon manager (`daemon_windows.go`, a `serve_suwu.sh` twin:
detached spawn + PID file + log rotation) — so the server gets the same
lifecycle however it was started. `schtasks /End` kills the short-lived task
process, *not* the detached server, so `userServiceRedirect` handles only
`install`/`uninstall`; `start`/`stop`/`restart`/`status`/`logs` fall through
to the Go daemon manager (PID-file based). `hasUserService` follows
"backend available" semantics on Windows (schtasks always exists), not
linux's "installed" semantics — onboarding gates its install step on it, and
a fresh machine has no task yet. Cross-platform hooks added to all three
backends: `hasUserServiceBackend`, `userServiceInstalled`, `userServiceNoun`,
`userServicePrompt`, `userServiceActive`. `suwu daemon` subcommand names stay
identical across platforms.

### 6.3 Catalogs

Add `windows-amd64` entries (arm64 deferred per §7 — x86_64-only scope) to
`tools/catalog.json` and `lsp/catalog.json` with pinned sha256; extend the
catalog golden tests. herdr-core: `windows-amd64` zip entry (§3.12) plus the
zip-aware fetch/embed path; `release.yml` then just works for the new matrix
target.

### 6.4 (removed) Hybrid WSL shells

Rejected by the 2027-01-02 scope decision (§3.3): native sessions are
pwsh/powershell/cmd only. UNC file access to `\\wsl$` trees (§4.4) remains —
it is plain Win32 file I/O, not a shell.

### 6.5 Release & CI

Add `windows-amd64` to `release.yml` (amd64-only per §7 decision 2; arm64
deferred); add a `windows-latest`
CI job (`go test ./...` + `go build ./cmd/Suwu`) — this is what catches
`syscall`-class regressions cross-compilation cannot; keep the Linux job as
the release authority.

### 6.6 Phasing (proposal)

| Phase | Deliverable |
|---|---|
| 1 | ✅ **Done (2027-01-03).** `pkg/pty` platform-split backend: `backend_unix.go` keeps `creack/pty` (`StartWithSize` — `Setsid`/`Setctty` + parent-side slave close are load-bearing), `backend_windows.go` uses xpty's ConPTY, both behind a `ptm` interface; xpty promoted to a direct dep. pwsh-only resolver (`shell_unix.go`/`shell_windows.go`) with an actionable missing-pwsh error. `foreground_windows.go` stub. `RepaintSignal` token replaces the raw `syscall.SIGWINCH` call site. `forward_ports_windows.go` stub + `xdisplay.go` tagged `!windows` with a 410 Gone Windows handler. **Verified:** Linux build + full tests green; `GOOS=windows` build + vet green for `pkg/pty`/`pkg/session`/`pkg/server`; gofmt clean. Remaining full-module blockers (P2/P3): `cmd/Suwu` (service funcs — P2; `use.go` `syscall.Kill`), `pkg/xdisplay` package itself (tag out — P3). The `syscall.Exec` sites previously listed as blockers here are **not** blockers — Go 1.27 has Windows `syscall.Exec` (§3.4). Runtime verification on real hardware: §6.7 checklist. |
| 2 | ✅ **Done (2027-01-03).** `service_windows.go` (Task Scheduler task backend + cross-platform hooks) + `daemon_windows.go` Go daemon manager (detached spawn `CREATE_NO_WINDOW\|DETACHED_PROCESS`, PID file, 5 MiB log rotation, `pkg/envfile`-based env resolution, `tail -f` twin for `logs`) + `daemon.go` split (`runEmbeddedDaemon` hook; the bash fallback stays on Unix). `use.go` tagged `!windows` + honest Windows stub; `pkg/xdisplay` made Windows-compilable via a `pidAlive` split (pulled into P2 — `cmd/Suwu` imports it). Onboarding §3.21 adaptations: backend-neutral prompts/preflight, pwsh prerequisite check, `/var/log` option hidden on Windows, honest step-4 skip message, `userServiceActive()` verify gate. `pkg/update`: platform PID helpers (`pid_unix.go`/`pid_windows.go`) + `suwudir.DataDir()` PID-file resolution. **Verified:** Linux build + full tests green; `GOOS=windows` build + vet (incl. tests) green for the **whole module**. Discovered but not fixed: linux onboard fresh-install gating bug — §3.21. |
| 3 | ✅ **Done (2027-01-03).** CLI passthrough (§3.4): `syscall.Exec` turns out to be an always-`EWINDOWS` stub — `runTool` now skips `Exec` on Windows (straight to spawn-and-wait), and `suwu hc` gained a spawn-and-wait path (it was broken: failed `Exec` → error + exit 1). Port lister: real `GetExtendedTcpTable` via lazy DLL (OWNER_PID_LISTENER class, IPv4+IPv6; x/sys does not export the API); the `dwLocalPort` byte order is the one unverified part — §6.7 item 11. FS guards (§3.18): new `pkg/winname` (reserved device names + trailing dot/space, no-op on non-Windows) applied to both upload handlers + `pkg/install` (archive members + staged tree); symlink guards already existed; error surfacing already returned `err.Error()`. **Verified:** Linux tests green (new `winname` tests); `GOOS=windows` build + vet green. |
| 4 | ✅ **Done (2027-01-03).** Catalogs: `windows-amd64` (+`windows-arm64` where upstream ships it) entries for 9 tools + all 5 LSP servers — URLs/sha256s verified against GitHub release digests, layouts listed from the actual assets; `platformRe` widened in both catalogs; golden test extended. **mise** added on all six platforms (one pin, v2027.1.1) + shims integration (`pkg/tools/manual.go` search dirs, `pkg/server/git.go` `miseShimDirs`). herdr-core: zip-aware `fetch-herdr-core.sh` (repackages zip→tar.gz; both paths tested against the live server) + `bin.go` `installRelease` (magic-byte format detection, ConPTY sidecar extraction, `.exe` managed name); LSP installer `.exe` fallback. `herdr` CLI excluded — ConPTY ownership collision with herdr-core (§3.10). **Verified:** Linux tests green; `GOOS=windows` amd64 build+vet and arm64 core-package build green. |
| 5 | ✅ **Done (2027-01-03).** `install.ps1` (pwsh prerequisite + winget offer, GitHub latest release, `%USERPROFILE%\.local\bin`, user PATH, SmartScreen hint, onboard handoff); release matrix `windows-amd64` (zip packaging, cross-compile from ubuntu); `windows` CI job (build + vet + portable test subset); README + website install docs (pwsh prerequisite, SmartScreen, firewall, CA import). winget/scoop manifests deferred (§7 Q7). |
| 6 | Polish: VT-mirror mouse-mode detection, PS7 `suwu send`; OSC 7 CWD restore only if the degradation proves impossible (§7 Q4); winget/scoop deferred (§7 Q7) |

Phases 1–3 are "it runs and stays running"; 4–5 are "it's usable and
installable"; 6 is the differentiating polish.

### 6.7 P1 runtime checklist (Win11 — needs real hardware)

Compile-level P1 is verified; these items need a real Windows machine
(maintainer tests on Win11, §7 Q1). They run once `cmd/Suwu` builds for
Windows — P2 lands `service_windows.go`, and `use.go`'s `syscall.Kill`
needs a `runtime.GOOS` branch or tag; until then a throwaway stub of the
three service functions is enough for a smoke test.

1. **Session start:** `suwu serve` → browser terminal spawns pwsh; prompt
   renders; `echo hi` works; colors intact (ConPTY VT stream).
2. **Resize:** drag the browser window → PTY resizes; a full-screen TUI
   (vim/less) redraws correctly.
3. **Exit code:** `exit 3` in the terminal → session closes; server-side
   exit code is 3 (the `ProcessState.ExitCode` path — Windows `Process.Wait`
   reports non-zero exits with a nil error).
4. **Ctrl+C:** Ctrl+C at the pwsh prompt interrupts a running command
   (CTRL_C_EVENT → SIGINT delivery).
5. **Missing pwsh:** temporarily rename pwsh off PATH → new terminal tabs
   show the actionable install error, not a crash or a fallback shell.
6. **No orphans:** kill the server with sessions open → no orphaned
   conhost/pwsh processes (Task Manager).
7. **Mouse degradation:** a mouse-enabled TUI receives no garbage; mouse
   reports are stripped (§3.2) — same behaviour as macOS today.
8. **CWD degradation:** the terminal tile shows no cwd/foreground (§3.2) —
   expected, darwin parity.
9. **X display tile:** `/ws/xdisplay` answers 410 Gone; the tile hides or
   shows the honest message (§3.13).
10. **`suwu code file:line`** from pwsh opens the right file/range
    (drive-letter parsing verified statically, §4.6).
11. **Port lister:** with the server running and known ports listening
    (e.g. 8181), the server-ports endpoint / forward tile's port detection
    returns the right ports — this verifies the `GetExtendedTcpTable`
    `dwLocalPort` byte order, the one unverified part of P3 (§6.6 row 3).
12. **CLI passthrough:** `suwu exec <installed-tool>` and `suwu hc` run the
    tool with inherited stdio and pass the exit code through (the
    spawn-and-wait path, §3.4).
13. **Reserved-name uploads:** uploading a file named `CON.txt` through the
    Files or Dropbox tile is rejected with a clear error (§3.18); normal
    names still succeed.

---

## 7. Decisions (2027-01-02) — all resolved

1. **Minimum OS — decided: Windows 10 1809+** (ConPTY's floor). Testing
   reality: the maintainer is on Win11 and will test **only on Win11**; Win10
   1809+ is the support target without dedicated test hardware. Document
   known 10-only gaps as they surface; no Win10 test farm.
2. **Architecture — decided: x86_64 (amd64) only** for v1. `windows-arm64`
   deferred even though upstream builds exist for all five LSP servers, pig
   and fresh (§3.10, §3.11) — revisit when there is demand/test hardware.
   Consequence: the herdr-core (§3.12) and oxker arm64 gaps are moot for v1.
3. **Baikal/herdr-core — resolved.** Windows x86_64 builds exist at the
   pinned 0.1.23 (zip asset; `install.ps1` upstream), so Baikal and `suwu hc`
   are amd64 features with catalog work, not a blocker (§3.12). The arm64
   sub-question is settled by decision 2 (amd64-only): no tile-hiding logic
   needed in v1.
4. **OSC 7 CWD restore — decided: degrade first.** Ship v1 with the
   darwin-parity degradation (no cwd display/restore); do **not** build the
   OSC 7 phase in v1. If the degradation proves impossible (rather than merely
   imperfect), drop the feature outright.
5. **asdf → mise — decided: mise for Windows.** Add **mise** to the catalog
   (§3.10, §4.2 item 16 — native Rust binary, x64 verified, winget/PowerShell
   installer); it is the version manager on Windows, replacing asdf there
   (§4.3). asdf stays in the linux/darwin catalog for v1; migrating those
   platforms to mise too is a possible later step, out of scope.
6. **Signing — decided: ship unsigned; yes, it works from pwsh.** Answer to
   the question asked: an unsigned `.exe` runs fine — signing is never
   required for execution. SmartScreen only fires on files carrying
   **Mark-of-the-Web**, which browsers attach; downloads via `curl.exe` /
   `Invoke-WebRequest` / `irm | iex` do **not** write the zone-identifier ADS,
   so an `install.ps1` install produces no SmartScreen prompt. Remaining
caveats, documented not engineered around: (a) a browser-downloaded zip
   carries MOTW → SmartScreen warning → right-click → Properties → Unblock
   (the documented fallback); (b) enterprise AppLocker/WDAC policies may still
   block unsigned binaries — out of scope for personal use. A code-signing
cert is deferred; revisit if distribution grows (PiG's sigstore-everything is
the precedent that it is achievable, §3.15).
7. **Distribution — decided: `install.ps1` is enough.** winget manifest /
   scoop bucket / npm packages deferred (§3.15).
8. **Scope — decided: this doc is the native-Windows scope record.** It
   stands on its own; sequencing vs the WSL plan is a separate product
   decision, not a dependency of this document.
9. **suwu-max — decided: not needed for Windows.** Excluded (§3.14, §4.3);
   `install.ps1` is the Windows install story.

---

## 8. Verdict

The native port is **feasible and cheaper than it looks on the compile side**
(two packages stand between `GOOS=windows` and a green build; the ConPTY
library is already in the dependency graph; herdr-core — the Baikal engine —
has a verified Windows x86_64 build), but the honest center of gravity
is elsewhere: **session state, the service/daemon story, the catalogs
(tools/LSP/herdr zip), and distribution** are the real work. Three features
(X display tile, `witr`, asdf-as-bash) cannot work natively at all in v1 —
 mise is the decided native replacement for asdf on Windows (§3.10, §7 Q5) —
and herdr-core/Baikal are amd64-only, which is moot for v1 since the scope is
amd64-only (§7).

Scope decisions are recorded in §7 (2027-01-02): Win10 1809+ target (test on
Win11), x86_64-only, unsigned-but-usable distribution via `install.ps1`,
mise replaces asdf on Windows, no suwu-max, OSC 7 degraded-first, this doc as
the standalone scope record.

Recommendation: treat this doc as the scope record; if/when native Windows is
greenlit, phases 1–3 + 5 of §6.6 are the shippable core, with the WSL plan
shipping first as the supported Windows path.