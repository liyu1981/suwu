# Code Explorer — LSP Support Plan

Status: implemented (P0–P3).

## 1. Goal

Add optional Language Server Protocol support to the Code Explorer tile.

- LSP is **manually triggered** per tile (off by default, switched on by the
  user). When the user closes a code explorer tile, its LSP process is turned
  off.
- First batch of languages: **Rust, Python, TypeScript/JavaScript, Go, Zig**.
- Suwu **installs the LSP server binaries itself** (via a separate LSP catalog,
  not `tools/catalog.json`), and presents the language servers in the Code
  Explorer app settings.

## 2. Where it lives

Suwu is a Go server + Vite/React frontend. The Code Explorer tile is an iframe
(`/code?pane=…`) hosting plain `monaco-editor`
(`frontend/src/components/codeexplorer/`). The browser cannot spawn processes,
so LSP is **server-side and proxied over WebSocket** — the same shape
`pkg/server/baikal.go` already uses.

New/moved pieces:

| Piece | Location |
|---|---|
| LSP process manager + install engine | `pkg/lsp/` (new package) |
| HTTP/WS endpoints | `pkg/server/lsp.go` |
| Catalog of server binaries | `lsp/catalog.json` (new; embedded like `tools/catalog.json`) |
| LSP client + Monaco wiring | `frontend/src/lsp/` (new dir) |
| Toolbar toggle, status, settings UI | `frontend/src/components/codeexplorer/*`, `frontend/src/components/dialogs/CodeExplorerSettings.tsx` |

## 3. Lifecycle — manual on, off when the tile closes

- **Off by default.** A toggle button in the Code Explorer tab bar
  (`frontend/src/components/codeexplorer/TabBar.tsx`, next to the tree/search/
  open-file buttons): "LSP", with state `off | starting | ready | error` for
  the active tab's language. (It briefly lived in the WM tile toolbar in
  `frontend/src/wm/plugins/code.tsx`; moved into the tab bar because the corner
  toolbar is hover-only and easy to miss.)
- **Switching on**: the client resolves the tile's workspace root (the tile's
  `dir` param, or the common base directory of open tabs) and opens
  `/ws/lsp?pane=…&lang=…&root=…&token=…`. The server spawns the server binary from
  `~/.suwu/lib/lsp/<tool>/` (see §4a) and binds the session to that `paneId`.
- **Switching off**: send LSP `shutdown` + `exit`, close the socket, reap the
  process.
- **Tile close**: the iframe sends a bye on `pagehide`/unmount and closes the
  socket. Because an iframe can die without any message (crash, reload, WM
  bug), **the server is the source of truth**: when the last WebSocket for a
  session detaches, the manager sends `shutdown`/`exit`, then `SIGTERM` after
  ~5 s and `SIGKILL` after ~10 s. No client-side request is required for
  correctness.
- **One LSP server process per tile connection** (no cross-tile sharing in
  v1). Closing tile A never affects tile B, and "tile closed" ⇒ "its server is
  gone". Refcounted sharing by workspace root is a possible later optimization,
  but must preserve the same guarantees.
- **Not persisted** in `CodeExplorerSessionState`: a reload comes back with LSP
  off.
- Process hygiene follows `AGENTS.md`: kill by PID (the one we spawned), never
  by pattern; per-connection cap; an idle reaper so a leaked socket can never
  leave a process behind.

## 4. First batch of languages

A **registry** (`pkg/lsp/registry.go`) is the single source of truth used by
both the server and the settings UI:

| Monaco language id | Server | Catalog tool | Install shape | Extra requirement | Root markers |
|---|---|---|---|---|---|
| `rust` | `rust-analyzer` | `rust-analyzer` | prebuilt GitHub binary (`archive: none`) | Rust toolchain on PATH (manual) | `Cargo.toml` |
| `python` | `ty` (`ty server`) | `ty` | prebuilt GitHub binary (`archive: none`, like ruff/uv) | none for the server; Python interpreter only for project env resolution (`.venv` auto-detected) | `pyproject.toml`, `setup.py`, `.git` |
| `typescript`, `javascript` | `tsrs --lsp -stdio` (VoidZero/oxc, Rust port of the TypeScript 7 compiler + language server) | `tsrs` | pinned `@tsrs/<platform>` npm registry tarball (native binary + default `.d.ts` libs) | none (native binary, no Node needed to run) | `tsconfig.json`, `jsconfig.json`, `package.json`, `.git` |
| `go` | `rs-gopls` (Rust LSP for Go) | `rs-gopls` | prebuilt GitHub release tarball (`archive: tar.gz`) | Go SDK on PATH (rs-gopls needs a Go toolchain at runtime) | `go.work`, `go.mod`, `.git` |
| `zig` | `zls` | `zls` | prebuilt GitHub binary | Zig (for version matching; zls checks the zig version at start) | `build.zig`, `.git` |

Notes:

- `frontend/src/components/codeexplorer/languages.ts` currently has no `zig`
  mapping; add `.zig → zig` (and `.zon` if cheap).
- **Python uses `ty` (Astral)**, launched as `ty server`. It ships standalone
  prebuilt binaries on GitHub releases (`astral-sh/ty`), so it is a plain
  catalog row and needs no Python toolchain to
  run. It is still pre-1.0: pin an exact version in the catalog, and expect the
  pin to move occasionally. Project environment resolution (virtualenv, python
  version) uses the workspace's `.venv`/`pyproject.toml`; the discovered
  interpreter path is passed via the registry's server settings, overridable
  in Code Explorer settings later if needed.
- **TypeScript/JavaScript uses `tsrs`** (VoidZero / oxc-project, the Rust port
  of the TypeScript 7 compiler and language server), launched as
  `tsrs --lsp -stdio`. It speaks the TypeScript 7 LSP protocol and covers
  diagnostics, hover, go-to-definition, references, rename, completions with
  auto-imports, code fixes and formatting.
  - It is a Rust binary, and the **prebuilt binaries** are what we install. The
    only published channel is npm's platform packages (`@tsrs/linux-x64-gnu`,
    `@tsrs/linux-arm64-gnu`, `@tsrs/darwin-arm64`, `@tsrs/darwin-x64`, …); the
    GitHub releases carry no binary assets (verified: only source archives).
    So we fetch the pinned `@tsrs/<platform>` tarball straight from the npm
    registry with its sha256 — **no Node, no npm CLI, no compile** at install
    or run time. Functionally this is the same as a GitHub prebuilt asset,
    just a different URL.
  - The platform package is more than one file: the native binary **plus** the
    TypeScript default `.d.ts` libraries at the package root, and `tsrs`
    expects them beside the binary. So the LSP catalog's install step unpacks a
    pinned tarball into `~/.suwu/lib/lsp/<tool>/` keeping its internal layout
    (§4a.1) — nothing is exposed in `~/.suwu/bin`.
  - `tsrs` versions track the TypeScript version it ports (majors/minors follow
    TypeScript: `7.1.x`), so pin an exact version in the catalog and expect the
    pin to move as TypeScript 7 ships.
- **Go uses `rs-gopls`** (https://github.com/o0olele/rs-gopls), a Rust
  language server for Go with **prebuilt GitHub release tarballs**:
  `rs-gopls-x86_64-unknown-linux-gnu-vX.Y.Z.tar.gz`,
  `rs-gopls-aarch64-unknown-linux-gnu-…`,
  `rs-gopls-aarch64-apple-darwin-…` (plus a `SHA256SUMS` file; current
  `v0.1.4`). No suwu-side CI build is needed — `go install` and the launcher
  are only upstream's delivery paths; we fetch and verify the tarball directly,
  which is exactly today's `archive: tar.gz` catalog shape, and launch
  `rs-gopls` with no args (stdio).
  - **Platform gap**: upstream publishes no `darwin-amd64` (Intel Mac) build;
    sources build with Cargo there. Since the catalog platform keys include
    `darwin-amd64`, the `rs-gopls` entry either omits that platform (settings UI
    shows the language as unsupported on that machine) or falls back to a
    manual hint. Decide when writing the catalog row; Linux amd64/arm64 and
    macOS arm64 (suwu's supported set) are covered.
  - rs-gopls still needs a **Go SDK** (Go 1.22+) at runtime for module
    resolution, so `go` remains a prerequisite even though the server binary is
    prebuilt.
  - Pin an exact version in the catalog; the project is young (`v0.1.x`), so
    expect the pin to move and re-check the launch flags then.
- `rust-analyzer` and `zls` are pinned prebuilts, so they are plain catalog
  rows. `zls` must match the local `zig`; the catalog entry stores a supported
  version and the UI warns on mismatch.

## 4a. Install location — `~/.suwu/lib/lsp/<tool>/`

LSP server binaries are installed under `~/.suwu/lib/lsp/<tool>/` and are **not**
placed in `~/.suwu/bin` (no symlink, no shim, nothing on `PATH`). Suwu's LSP
registry knows the per-server path and launches it directly, so nothing needs
to be discoverable by name.

Why: `~/.suwu/bin` is the user-facing tool bin directory that the Tools
settings screen scans — LSP servers living there would show up as everyday
CLI tools (and could collide with a user-installed `gopls`, `tsrs`, etc.).
Keeping them in `~/.suwu/lib/<tool>/` keeps that screen unambiguous: language
servers appear only in **Code Explorer → Settings → Language Servers**.

### 4a.1 A separate LSP catalog — `lsp/catalog.json`

LSP servers are **not tools** and do not go into `tools/catalog.json`. A new
`lsp/catalog.json` holds them; suwu already embeds and installs `tools/` the
same way, so the shape carries over:

- `lsp/catalog.json` is embedded in the Go binary (like `tools/catalog.json`),
  validated at startup, and served through new endpoints: `GET /api/lsp/servers`,
  `POST /api/lsp/servers/install`, `POST /api/lsp/servers/uninstall`.
- Schema: per entry — `name`, `label`, `version`, pinned per-platform download
  (`url`, `sha256`, `archive`, `strip`), the executable path within the
  extracted tree, and `requires` (Go SDK / Zig / Rust toolchain). It mirrors
  the tools catalog's pinned-archive design but installs into
  `~/.suwu/lib/lsp/<tool>/` instead of `~/.suwu/bin`, keeping the internal
  tarball layout (needed for `tsrs`'s `.d.ts` libs).
- The generic Tools settings screen does not list these servers at all — no
  `lsp` marker or filtering needed, since the data simply isn't there. The
  language servers live only in **Code Explorer → Settings → Language Servers**.
- Uninstall removes `~/.suwu/lib/lsp/<tool>/` and its stamp.
- The tools catalog stays untouched, so its release builders and `suwu-max`
  bundling are unaffected.

## 5. Settings surface

`CodeExplorerSettings.tsx` gets a **Language Servers** section:

- One row per registry entry: language name, server name, status badge
  **Installed (version) / Not installed / Running / Failed**, and an **Install**
  button.
- Served by the new `/api/lsp/servers*` endpoints backed by `lsp/catalog.json`
  (§4a.1). The install engine can reuse `pkg/tools`' verified-download/stamp
  logic (same pinned-archive rules) but writes under `~/.suwu/lib/lsp/`; the
  Tools screen is unaffected because these entries live in their own catalog.
- Rows whose prerequisite is missing (Go SDK / Zig / Rust; not Python or
  TS/JS — `ty` and `tsrs` are standalone native binaries) show the
  prerequisite hint instead of a broken Install button — the same pattern the
  Tools screen already uses for `manual` tools.
- Footer hint explains the manual-trigger rule: servers only run while a code
  tile has LSP switched on.

## 6. Frontend integration

- **Protocol client**: a small hand-rolled LSP client in `frontend/src/lsp/`
  (`client.ts` + `convert.ts`), wrapped for the tile by
  `useLspSession` in `frontend/src/components/codeexplorer/useLsp.ts`.
  - Option B — hand-rolled JSON-RPC with our own diagnostics/hover providers —
    was the original fallback; it became the primary path because Option A is
    no longer available for this repo: `monaco-languageclient` v8+ only works
    with the @codingame/monaco-vscode fork of Monaco (v7 pins monaco-editor
    0.45.0 exactly), and Suwu runs plain `monaco-editor` 0.56. Likewise
    `vscode-languageclient` requires a `vscode` module this app does not have.
    The hand-roll is deliberately narrow: the initialize handshake, document
    sync, and the four v1 features. Wire types come from
    `vscode-languageserver-protocol`, so the protocol shapes stay authoritative
    even though the client logic is ours.
  - Monaco here is plain `monaco-editor`, which the client adapts to directly
    (markers, hover, completion, definition providers).
- **Wiring in `useCodeExplorer.ts`**: per open tab → `didOpen` with the current
  model text and `languageId`; edits → debounced incremental `didChange`;
  save → `didSave`; tab close → `didClose`. The server reads the real
  filesystem, so definitions resolve to paths that open through the existing
  `openPath` flow.
- **Features in v1**: diagnostics (→ Monaco markers, surfaced in the existing
  gutter and status bar), hover, completion, go-to-definition.
  Format-on-save, rename, references are follow-ups.
- **TS/JS conflict**: Monaco's built-in TypeScript worker already provides
  completions/diagnostics for `typescript`/`javascript` (TypeScript 5-style
  service). When LSP is toggled on for a TS/JS tab, disable the built-in service
  (`typescriptDefaults` / `javascriptDefaults` diagnostics off) so users do not
  see doubled squiggles; leaving LSP off restores it. (Decision point —
  alternative: exclude TS/JS from v1.)
- **Status bar**: `StatusBar.tsx` shows an LSP chip — starting / ready / error
  with the server name, plus click-to-restart.

## 7. Server design (`pkg/lsp/`)

- `Manager`: map `paneId → session`; spawn with a fixed binary path from
  `pkg/bindir`, cwd = workspace root, minimal env, `cmd.Wait` goroutine feeding
  the reaper.
- `Session`: owns stdio pipes, pumps JSON-RPC frames to/from the WebSocket,
  answers `workspace/configuration` with defaults, enforces message-size limits.
- Auth: route behind the existing token gate; WebSocket `Accept` with an
  explicit `Origin` allow-list, same pattern as `baikal.go`
  (`InsecureSkipVerify` + manual check).
- Config: registry entry supplies args, `initializationOptions`, and any
  `settings` a server needs (e.g. `ty`'s interpreter/venv path from the
  workspace's `.venv`).
- Errors: binary missing → 4xx with a machine-readable code the UI maps to
  "Install rust-analyzer" plus a shortcut into settings; process crash → notify
  the client and allow restart, never auto-loop.

## 8. Phases

1. **P0 — catalog & registry**: add `lsp/catalog.json` with the five entries,
   the `/api/lsp/servers*` endpoints and install engine, `pkg/lsp/registry.go`, and
   the Language Servers section in Code Explorer settings. Delivers installable
   servers with no editor wiring; testable on its own.
2. **P1 — server bridge**: `pkg/lsp` manager + `/ws/lsp`, shutdown/reap
   semantics, Go tests using a tiny fake LSP server to prove no process
   outlives a closed socket.
3. **P2 — editor**: `monaco-languageclient` wrapper, toolbar toggle,
   didOpen/didChange/didSave/didClose, diagnostics + hover + completion +
   definition, status chip.
4. **P3 — polish**: restart/error UX, TS built-in suppression, prerequisite
   hints, i18n strings, docs.

## 9. Decisions (resolved)

1. **Install location**: LSP tools live under `~/.suwu/lib/<tool>/` and are
   **not** exposed in `~/.suwu/bin`; suwu knows their paths and calls them
   directly. See §4a.
2. **Go**: use `rs-gopls` prebuilt release binaries.
3. **TS/JS**: included in v1, with Monaco's built-in TS service disabled while
   LSP is on.
4. **Process sharing**: one server process per tile.
5. **Persistence**: never remembered — LSP always starts off.
6. **Protocol client**: hand-rolled and narrow (`frontend/src/lsp/`), because
   `monaco-languageclient` (Option A) only supports the @codingame Monaco fork
   or monaco-editor 0.45, neither of which fits this repo. Wire types are
   imported from `vscode-languageserver-protocol`; the transport is the suwu
   bridge (one JSON-RPC message per WebSocket text frame, plus `__suwu`
   control frames for the server announcement and crash reports).
