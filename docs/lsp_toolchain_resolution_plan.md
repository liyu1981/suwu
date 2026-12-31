# LSP toolchain resolution: auto-detect + user overrides

Status: P0–P2 implemented (resolver, registry consolidation, `tools` in the
status response, read-only UI strip; toolpaths store, `GET/PUT
/api/lsp/servers/toolpaths`, SUWU_* env overrides, Set/Reset UI; spawn-time
PATH injection with asdf `ASDF_DATA_DIR` handling). P3 (optional
minimum-version parsing) pending. Extends
`docs/code_explorer_lsp_support_plan.md` (§ catalog servers with `requires`).

## Problem

Three catalog entries declare a `requires` prerequisite:

| Server | requires | binary probed |
| --- | --- | --- |
| rust-analyzer | "Rust toolchain" | `rustc` |
| rs-gopls | "Go SDK 1.22+" | `go` |
| zls | "Zig" | `zig` |

`pkg/lsp/registry.go` `HasPrerequisite` answers with `exec.LookPath` **inside
the daemon**. The daemon is normally launched by the systemd user service
(`suwu daemon` redirects to `systemctl --user` when the service file is
installed), and that environment carries only the stock system PATH — no
`~/.cargo/bin`, no `~/.asdf/shims`, no `~/go/bin`, because those are added by
`~/.bashrc`/`~/.profile`/asdf init, which interactive shells source and the
user manager never does. Result: the settings rows report "not found on this
machine" while the same commands work in the user's terminal. Observed on a
real install: daemon PATH was
`/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin:/usr/games:...`
and all three lookups failed.

The badge is only the visible half. `pkg/lsp/manager.go` starts servers with
`cmd.Env = os.Environ()`, so **the server processes inherit the same minimal
PATH**. That is functional, not cosmetic:

- **gopls** shells out to `go` (`go env`, `go list`) to load packages; without
  it, package loading fails or degrades badly.
- **rust-analyzer** wants `cargo`/`rustc` for proc-macro expansion and build
  scripts (basic navigation works without them).
- **zls** invokes `zig` (e.g. `zig env`) to locate the standard library.

So the fix must cover both the badge and the spawn environment.

## Goals

1. Auto-detect the required toolchain binaries even when the daemon PATH is
   minimal, and show the user *what* was found and *where*.
2. Let the user override each binary's location from the Code Explorer
   settings (the same place the badge lives).
3. Feed the resolved binaries into the LSP server child processes' PATH, so
   gopls/rust-analyzer/zls actually work under a systemd-launched daemon.

## Non-goals

- A general daemon-environment fix (operators can still use
  `systemctl --user import-environment` or an `Environment=PATH=` line; this
  plan makes Suwu self-sufficient instead).
- Enforcing minimum versions ("Go SDK 1.22+"): parsing stays a display
  nicety, stretch goal only.
- Installing or downloading toolchains.

## Design

### 1. Resolution model — new `pkg/lsp/toolpath.go`

Tool keys: `rustc`, `cargo`, `go`, `zig` (`cargo` rides along with
rust-analyzer; per-binary, not per-server, because one `go` serves every Go
consumer).

Resolution order per tool, first hit wins:

1. **User override** from the settings store (§2). Must be an absolute,
   existing, executable path; if it rots later, fall through to auto-detection
   and flag it in the UI rather than hard-failing.
2. **Env override**: `SUWU_RUSTC`, `SUWU_CARGO`, `SUWU_GO`, `SUWU_ZIG`
   (same validation; covers scripted/headless setups where editing the JSON
   is awkward).
3. **`exec.LookPath`** on the daemon PATH — already correct when the daemon
   was started from a full shell; keep it ahead of probing so an explicit
   environment beats guesses.
4. **Probe well-known locations** (existence + exec bit only; never execute
   during resolution):
   - rustc/cargo: `~/.cargo/bin`, `~/.rustup/toolchains/*/bin`,
     `/usr/local/cargo/bin`, `/opt/homebrew/bin`, `/usr/bin`,
     asdf/mise install dirs (§ "version managers").
   - go: `~/sdk/go*/bin`, `/usr/local/go/bin`, `/opt/homebrew/bin`,
     `/usr/lib/go*/bin`, asdf/mise install dirs.
   - zig: `/opt/homebrew/bin`, `/usr/local/bin`, asdf/mise install dirs,
     `~/zig*` unpacked dirs.
5. Not found → `RequiresMet` stays false; the UI now explains it and offers
   "Set path".

Each resolution records `{tool, path, source}`, `source ∈ user | env | path |
detected | missing`, so the UI can say *why* a row is green or red.

**Version-manager nuance.** Prefer real binaries over shims:

- asdf: `~/.asdf/installs/<tool>/*/packages/bin/<bin>` (golang nests under
  `packages/bin`), newest version dir wins. The `~/.asdf/shims` fallback is
  usable but shims need `ASDF_DATA_DIR`; if a shim is the only hit, the spawn
  env (§4) sets `ASDF_DATA_DIR` too.
- mise: `~/.local/share/mise/installs/<tool>/*/bin/<bin>`; mise shims are
  self-contained and safe to use directly.

**Caching.** In-memory per daemon run; invalidated on toolpath save and on
install/uninstall. Probing is a handful of `Lstat`s — no `--version` spawns.

### 2. Storage — server-side JSON, baikal-tabs pattern

`~/.suwu/lsp-toolpaths.json`, modeled on `pkg/server/baikal_tabs.go`: one
small JSON object (`{"go": "/abs/path", ...}`), atomic write, shape/size
validation, last-writer-wins. Server-side (not localStorage) because the
daemon needs it at spawn time and it should follow the user across browsers.

API: extend the existing `/api/lsp/servers` dispatcher (`pkg/server/lsp.go`)
with `toolpaths` (GET + PUT). PUT validates every entry — absolute path,
exists, executable, `~` expanded — and answers 400 with the offending value
otherwise; success returns the fresh resolved view so the UI refreshes in one
round trip.

### 3. Status surface — `registry.go`

- Consolidate the free-text `requires` strings ↔ binary mapping into one
  table (`toolForRequires`), replacing today's switch duplicated inside
  `HasPrerequisite`. Unknown strings keep today's "treat as present"
  behaviour, but a typo'd known string can no longer silently disable a check.
- `RequiresMet` becomes "every referenced tool resolved by any means".
- The list response gains `tools: [{key, label, path, source}]` for the
  referenced keys (rustc, cargo, go, zig) — only those, so the payload stays
  tiny.

### 4. Spawn-time PATH injection — `manager.go` (the functional fix)

At `Attach`, build the child env instead of passing `os.Environ()` through
verbatim:

- Prepend the directories of the resolved tools relevant to *this* server
  (derived from its `requires`: gopls → `go` dir; rust-analyzer → `cargo` +
  `rustc` dirs; zls → `zig` dir) onto `PATH`.
- If any hit came from an asdf shim, also set `ASDF_DATA_DIR`.
- Pure helper `childEnv(base []string, tools []string, extra map[string]string) []string`
  — unit-testable without spawning anything.

With this, gopls package loading works under systemd even when the user sets
nothing.

### 5. UI — `LspServersSection`

Replace the bare amber suffix under each requires-row with a small toolchain
strip per referenced tool:

- `rustc ✓ ~/.cargo/bin/rustc (detected)` / `✗ not found — [Set…]`
- `Set…` → inline input (or reuse the settings dialog field pattern) → PUT
  `toolpaths` → refetch; `Reset` clears the override back to auto.
- Show the source label (user / env / detected / PATH) so the systemd PATH
  divergence is self-explanatory instead of mysterious.
- No `--version` runs for the list view (existence only).
- i18n: insertion-only additions to `en.json` / `zh_CN.json`.

### 6. Edge cases

- Override pointing at a broken/binary-rotted path: validated on save; at
  resolution time it falls through to auto-detect with a UI flag.
- Multiple installed versions (asdf/mise): newest semver dir wins; the user
  override wins over everything.
- arm64 linux: probes are arch-agnostic; `/opt/homebrew` entries are inert
  there and kept for future macOS builds.
- Other daemon shell-outs (e.g. tools that invoke `go build`) have the same
  PATH divergence — explicitly out of scope here, noted so it isn't
  rediscovered as a bug.

### 7. Testing

- Resolver unit tests against a fake `HOME`: fake executables under
  `~/.cargo/bin`, `~/.asdf/installs/golang/<ver>/packages/bin/go`, etc.;
  precedence (user > env > PATH > probe); real-beats-shim; broken-override
  fallthrough; missing-everything → `missing`.
- toolpaths store: atomic write, corrupt-JSON recovery, PUT validation.
- `childEnv`: table test.
- Manual e2e under the real systemd daemon: badges clear via auto-detect;
  set an override and confirm it sticks across daemon restart; open a Go file
  and get gopls diagnostics (proves the child `go` works).

### 8. Rollout

- **P0** — resolver + `registry` consolidation + `tools` in the status
  response + read-only UI display. Badges become accurate via auto-detect
  alone.
- **P1** — toolpaths store + API + Set/Reset UI (+ env overrides).
- **P2** — spawn-time PATH injection + asdf `ASDF_DATA_DIR` handling
  (functional fix).
- **P3 (optional)** — minimum-version parsing for "Go SDK 1.22+", version
  display on hover.

P0+P1 are cosmetic-truth; P2 is the one that changes behaviour. Ship order
allows P2 alone to be pulled forward if gopls misbehaves in testing.