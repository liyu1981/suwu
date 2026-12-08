# Baikal TODO.md — a per-space task board

Status: **planned — no code yet.**
Owner area: Baikal tile (`pkg/server/baikal*.go`, `pkg/herdr` snapshot
decoration, `frontend/src/components/baikal/`), a new `pkg/todomd` parser
package, and a vendored `lutez` WASM release.

Reference visual: `/home/yli/.suwu/dropbox/image_5.png`. The useful idea is
structural: a row of **numbered tickets**, each with a title/body and a status
chip. The TODO drawer borrows that structure — not the cream paper, dark-red
panel, or kitchen vocabulary. Its
materials, typography, colours, and spacing come from the existing Suwu tile
design system, so it reads as another Baikal view, not a themed sub-app.

---

## 1. What the user gets

A Baikal **space** is a group of terminals whose root directory is its identity
terminal's `cwd` (`space.identityCwd`). If that directory contains `TODO.md`:

- the space row shows a small **todo icon** (and the collapsed icon rail shows a
  badge);
- clicking the icon selects the space and opens a **TODO strip at the top of
  the right panel**, above the terminal pills (tab) bar;
- the drawer shows only the markdown **task list items** in `TODO.md`, as a
  single row of tickets. Prose, headings, code blocks, tables, and ordinary list
  items are not tickets;
- each ticket's status and text are editable in place;
- the user can filter the list, switch its display order, create new tickets,
  and delete tickets;
- any ticket can be **sent to the active terminal**: a dialog previews and lets
  the user edit the text, then sends it with or without a trailing Enter;
- every save writes **only the changed task lines/bytes** back to `TODO.md`;
  everything else in the file is byte-for-byte untouched;
- saves are **debounced and coalesced**: a burst of typing or status changes
  becomes one write, never one request per keystroke;
- the close button on the right edge of the drawer collapses it; the terminal
  expands back and refits.

Non-goals for v1:

- a general markdown editor or preview;
- editing prose, headings, or non-task lists;
- drag-reordering tasks in the file (display order and filtering are view-only);
- due dates, assignees, reminders, or a database. `TODO.md` is the source of
  truth;
- syncing TODOs between spaces or to herdr-core. A TODO belongs to the
  directory, not to a terminal.

---

## 2. Task syntax and statuses

Use GFM task list items, which `lutez` recognises. Its
`NodeTaskListItemMarker` exposes the raw marker byte; the feature uses six
statuses, so no new markdown syntax is invented:

| source marker | status | board label |
|---|---|---|
| `[ ]` | `open` | Open |
| `[/]` | `doing` | Doing |
| `[!]` | `blocked` | Blocked |
| `[>]` | `review` | Review |
| `[x]` / `[X]` | `done` | Done |
| `[-]` | `cancelled` | Cancelled |

GFM itself only emits `[ ]` and `[x]`; `[/]`, `[!]`, `[>]` and `[-]` come from
the line scan, which accepts the whole set. A marker outside it is shown as Open
and is not rewritten until the user chooses a status.

Rules:

- A task is any `NodeListItem` whose first paragraph contains a
  `NodeTaskListItemMarker`, at any indentation or inside a blockquote. The AST
  is what excludes `- [ ] not a task` inside a fenced code block.
- Unknown marker bytes are shown as `open`, with the original marker preserved
  until the user changes the status (then it is normalised to a known marker).
- The first line after the marker is the **ticket text** (inline markdown is
  preserved as written). Continuation lines and nested children belong to the
  item but are read-only in v1; editing a ticket replaces only its first-line
  text span.
- Marker and text replacement preserve the bullet (`-`, `*`, `+`, or ordered),
  indentation, blockquote prefix, trailing spaces, and the line ending.

Example `TODO.md`:

````md
# Release week

Some prose that is not a ticket.

- [ ] Write the migration notes
- [/] Fix the login redirect
- [!] Waiting for the design review
- [x] Tag v0.2.0

```js
// the parser must ignore this:
// - [ ] not a ticket
```
````

The drawer shows four tickets, not the code-fence line.

---

## 3. UX

### 3.1 The icon

- **Expanded sidebar**: a 20 px checklist glyph at the right of the space row,
  before the space `⋯` menu. `title`/`aria-label`: “TODO.md” with the ticket
  count once known. Clicking selects the space and opens the drawer.
- **Collapsed rail**: the space icon gets a small todo badge in its corner.
  Clicking the badge opens the drawer for that space; clicking the rest of the
  icon still just selects the space.
- **No TODO.md**: no icon. Add an optional space-menu action **Create TODO.md**
  later (not required for v1); the file can always be created by hand.

`hasTodo` is part of the snapshot (see §4.1), so the icon appears without
opening every space. It is only a boolean; the count arrives with the drawer.

### 3.2 The drawer (one row of tickets)

Placement: inside `main`, **the first row, above the terminal pills (tab) bar**.
Opening it pushes the tab bar and the terminal down; it is a flex sibling, not an
overlay, so the terminal shrinks and xterm refits (the same contract as the
soft-input panel). It opens at **290 px**; the *floor* is not a fixed number
but `chrome + 224 + 16 + 6` — the measured header (and conflict banner) plus the
card's 1:1 minimum, the row padding and the resize handle — so a full card fits
with no scrollbar whether the header is one line on a wide tile or two on a
phone. A divider at the bottom edge is dragged to resize (up to 70 % of the
content area), nudged with the arrow keys when focused, and `Enter` resets it —
never below the floor. The height is remembered per tile in `localStorage`
(`suwu.baikal.todo-height`).

```
┌ Baikal ──────────────────────────────────── space: suwu-dev ─────────────┐
│  ☰ suwu-dev  TODO.md  7 tickets  [filter…] [Status 4/6 ▾] [FILE ORDER] [+] [×] │
│  ┌ #05 ─────┐ ┌ #02 ─────┐ ┌ #07 ─────┐ ┌ #01 ─────┐ ┌ #03 ─────┐      │
│  │ Write …  │ │ Fix …    │ │ Waiting… │ │ Tag v0.2 │ │ Rename … │  →     │
│  │ [OPEN]   │ │ [DOING]  │ │[BLOCKED] │ │ [DONE]   │ │[REVIEW]  │ scroll │
│  └──────────┘ └──────────┘ └──────────┘ └──────────┘ └──────────┘      │
├──────────────────────────── drag to resize ──────────────────────────────┤
│ [ suwu-dev zsh ] [ suwu-dev claude ] [ + ]                               │
├──────────────────────────────────────────────────────────────────────────┤
│                       attached terminal (xterm)                          │
└──────────────────────────────────────────────────────────────────────────┘
```

- **Header**: one flex-wrapping row with two groups — identity (checklist mark,
  `space.name`, `TODO.md`, ticket count, the saving/saved/error indicator) and
  controls (filter input, the status filter, the view-order toggle, `+` and the
  close `×`).
  - On a wide desktop tile both groups share a line.
  - Below roughly 600 px — the phone shell, or a narrow pane — the controls
    group wraps onto a second line **as a unit**, so the filter, status filter,
    order, `+` and close always sit together instead of the close button being
    left on a row of its own (what the five chips used to do).
  - There is deliberately no breakpoint: the row count follows the tile's actual
    width, and the header is measured and fed to the height floor, so wrapping
    never costs a card its height.
- **Open/close is remembered, per space.** The set of spaces that have the strip
  open travels with the tile's session state alongside the tabs and the active
  space, so a reload or a focus-mode iframe recreation restores the choice
  instead of starting closed. Each space keeps its own switch: leave A open and B
  closed and `a1` shows A's tickets while `b1` shows nothing; leave both open and
  each terminal shows its own space's board. The `×` closes only the space on
  screen — never someone else's.
- **List**: one row of cards, left to right, in the selected order. Cards never
  wrap into columns; a list longer than the strip scrolls sideways under a thin
  scrollbar. A status is a chip on the card, never a column header — there are no
  lanes, so nothing groups or reorders tickets by status behind the user's back.
- **Ticket**: a card built from the existing tile surface (`bg-white/[0.04]`,
  subtle border, `rounded-[6px]`), with a mono ticket ordinal (`#05`), editable
  text, a semantic status chip in the footer, and a small `⋯` menu. Hover lifts
  the card slightly; keyboard focus is visible. No drag.
- **Essence, not costume**: numbered tickets, a header rail, title/body/footer
  cards and status chips. No cream paper, no dark-red panel, no kitchen copy;
  material and type rules stay those of the rest of the tile.
- **Create**: a `+ ticket` button in the header; it inserts a ticket **in
  Review** (`- [>] `) at the **head of the list** — before the first surviving
  task, with that list's indentation and bullet — and shows the new card first
  in the row. While the create is pending the ticket numbers are re-derived so
  the new card is `#01` and nothing jumps when the save answers. Work is
  recorded after it has been done, not when it is first thought of.
- **Edit**: click text to edit inline (`textarea`, autosize); Enter/blur saves,
  Esc cancels. Click the status chip to choose a status.
- **Delete**: the card `⋯` menu has Delete, with confirmation. It removes the
  whole task item — its first line plus any continuation/nested lines in the
  item's raw span — and leaves surrounding text alone.
- **Filter**: a case-insensitive substring over ticket text, plus a status
  filter that is a **multi-select dropdown** (one `Status 4/6 ▾` button instead
  of six chips) — any combination such as Open + Doing + Blocked is valid, and
  **Show all statuses** is the escape hatch from an empty selection. The default
  is **Review + Blocked + Doing + Open**, with Done and Cancelled off, so the
  strip shows what is still in flight. An empty selection shows nothing rather
  than everything, and the choice persists per tile in localStorage.
- **View order**: a toggle switches between:
  - **Status order** (default): Review → Blocked → Doing → Open → Done →
    Cancelled, with file order kept inside each status — Review leads because
    `+` creates in Review and a new ticket is written at the head of the file,
    while Done and Cancelled sit at the far right and only appear when you turn
    them on;
  - **File order**: exactly the order the tasks appear in `TODO.md`.

  Both are a flat row of cards; neither groups, and neither writes a reorder back
  to the file. Text/status filters apply to both.
- **Empty states**: no `TODO.md` → “No TODO.md in this space” with a hint and a
  close; file exists but no tasks → “TODO.md has no task items”; parser/file
  error → a readable error and **Retry**, never a blank list.
- **Mobile**: the drawer occupies the full width of `main` (the terminal is
  mostly hidden while it is open); the row of cards scrolls horizontally. Close
  is the same right-edge button. The floating sidebar still closes on selection
  as today.
- **Busy/conflict states**: a small “Saving…” / “Saved” indicator sits in the
  header. Saves use the debounce/coalescing contract in §4.5, so holding a key
  or flipping several statuses produces one request, not a stream of them. A
  `409` (file changed on disk) shows “TODO.md changed on disk — reload” and
  refuses to overwrite. A failed write keeps the local edit visible with Retry.

### 3.3 Send to the active terminal

A ticket often describes the next command or prompt. Each ticket card has a
small **send** button (paper-plane glyph) in its footer, next to the status chip
and `⋯` menu.

- **Target**: the currently active Baikal tab's attached terminal. If no tab is
  open, the active tab is an observer (read-only), or the socket is not ready,
  the button is disabled and its title says why (`Open a terminal tab first`,
  `This tab is read-only`, `The terminal is reconnecting`).
- **Dialog** (shared `Dialog` component):
  - a textarea prefilled with the ticket text exactly as stored (inline markdown
    included), editable before sending;
  - a target line naming the space, tab, and terminal address;
  - **Send** (with Enter) and **Send without Enter** buttons;
  - keyboard: `Ctrl`/`Cmd`+`Enter` = send with Enter;
    `Ctrl`/`Cmd`+`Shift`+`Enter` = send without Enter; plain Enter inserts a
    newline in the textarea; Esc closes without sending;
  - a note: “Sending does not modify TODO.md.”
- **Delivery**: use the same paste path the shell tile uses for snippets —
  bracketed paste when the program requested it, followed by `\r` only for the
  with-Enter choice — then focus the terminal and close the dialog. The terminal
  echoes the text; nothing is executed until the user chose the Enter variant.
- **No new server route.** The content travels over the existing attach
  WebSocket, so there is no second command path to secure. Sending never writes
  `TODO.md`.

---

## 4. Architecture

### 4.1 Server: snapshot decoration

`GET /api/baikal/snapshot` already returns `herdr.Snapshot` with
`space.identityCwd`. Add one server-populated field:

```go
// herdr.Space
HasTodo bool `json:"hasTodo,omitempty"`
```

The core never sets it; `handleBaikalSnapshot` sets it by checking
`<identityCwd>/TODO.md` for a regular file (bounded to existing directory;
symlinks are not followed). Use a tiny per-server cache keyed by
`(clean cwd, mtime)` with a ~2 s TTL so an event burst does not call `stat` for
every space on every snapshot. `hasTodo` is a fact about the directory; it does
not depend on the core session.

Synthetic spaces with an empty `identityCwd` simply have no icon.

### 4.2 Server: TODO API

New file `pkg/server/baikal_todo.go`; routes under the existing auth and
same-origin checks:

| route | purpose |
|---|---|
| `GET /api/baikal/todo?spaceId=&session=` | read `TODO.md`, parse task items |
| `POST /api/baikal/todo` | apply ticket changes, create tickets |

**Resolve the path server-side.** The request carries only `spaceId` and
`session`, never a path. The server asks the session's core for its snapshot,
finds the space, and uses `space.IdentityCwd`. Missing/empty cwd → 404.
Reject if the resolved file is not a regular file, is a symlink, is larger than
64 MiB, or is not valid UTF-8. Open it through `os.Root` rooted at the space
directory, so `..` and symlink escapes are impossible.

**`GET` response**:

```json
{
  "exists": true,
  "spaceId": "s3",
  "path": "/home/yli/suwu-dev/TODO.md",
  "etag": "sha256:…",
  "mtime": "2026-12-02T…Z",
  "items": [
    {
      "id": "120-9f3a1c2b",
      "ordinal": 5,
      "line": 12,
      "status": "doing",
      "marker": "/",
      "text": "Fix the login **redirect**"
    }
  ]
}
```

- `id = "<rawStart>-<sha256(raw item)[:8]>"`, stable for a version of the file;
  it disambiguates two identical tickets.
- No client-visible byte offsets are required for writing. Keeping them out of
  the public shape means the client cannot ask the server to edit arbitrary
  bytes.
- `exists:false` is a 200 with `items: []`; the icon already hides the drawer
  entry point, but the endpoint is still safe to call.
- Add `ETag`/`If-None-Match` handling so a 2 s poll while the drawer is open is
  cheap.

**`POST` body**:

```json
{
  "spaceId": "s3",
  "baseEtag": "sha256:…",
  "updates": [
    { "id": "120-9f3a1c2b", "status": "blocked" },
    { "id": "160-1b2c3d4e", "text": "Reworded ticket" }
  ],
  "creates": [
    { "text": "New ticket", "status": "open" }
  ],
  "deletes": ["200-7d8e9f0a"]
}
```

Server algorithm:

1. Resolve the space directory and `TODO.md` as above; read current bytes.
2. Compare `baseEtag`; mismatch → `409 Conflict` with the current
   `etag`/`items` so the UI can reload.
3. Parse the current file; index items by `id`.
4. For each update, re-parse the item's first line and locate:
   - the marker byte inside `[ ]` (AST marker span, or the narrow line scan
     described below);
   - the first-line text span after the marker and one space.
   Build a byte replacement for **only** that marker or text span. Reject
   multi-line new text in v1; reject an id that no longer exists.
5. For each create, insert at the start of the **first task this batch does not
   delete** — the head of the list — reusing that item's indentation and bullet
   (`- ` when there is no surviving task, which falls back to the end of the
   file). Several creates keep their order. Status maps to its marker, and the
   file is still left with a trailing newline. Anchoring on a surviving item is
   what keeps a create from colliding with a delete of the current first ticket
   in the same batch, which would otherwise both claim byte 0 of that line.
6. For each delete, index the matching item by id and replace its entire raw
   span (first line + continuation/nested children) with nothing. Deleting the
   only line in a list leaves no stranded blank item; surrounding blank lines are
   preserved. Reject an id that no longer exists.
7. Apply updates/creates/deletes in descending byte order so earlier offsets
   stay valid. Never normalise the rest of the file (CRLF, BOM, trailing spaces,
   prose all keep their bytes).
8. Parse the result again (defensive); if it fails, return 500 and leave the
   file untouched.
9. Write atomically in the same directory: temp file with the original mode,
   `fsync`, `rename`. Record no backup; the etag/409 path is the safety net.
10. Return `{ etag, items }` for the new file.

**AST + narrow line scan.** The AST decides *which* list items are tasks (code
fences, prose, tables excluded). For the exact marker/text byte spans, scan the
item's first raw line, anchored by the AST item span:

```
^(\s*(?:>\s*)*)([-+*]|\d+[.)])(\s+)\[([ xX/>!-])\]([ \t]+)(.*)$
```

The AST span must contain the match. This keeps status/text replacement precise
without trusting a client-sent range, and it preserves indentation/blockquote
prefixes. If a line contains hard-break trailing spaces, the text span ends
before them so they survive an edit.

**Concurrency and locking.** The file is small and edits are user pace. A
per-path mutex in the server serialises read/parse/write and avoids two
requests racing the etag check. The browser is the only expected writer, but
`TODO.md` may also be edited by an agent; the etag conflict is the contract.

### 4.3 Lutez integration (`pkg/todomd`)

Use the **WASM release** of `liyu1981/lutez`, but run it **server-side** with
`wazero`, not in the browser.

Why server-side:

- the server already owns filesystem access, path validation, atomic writes,
  and etags; parsing there means the client cannot submit a byte range or an
  AST that disagrees with the file;
- the frontend gets a small, already-filtered domain model (`items[]`), so it
  needs no WASM loader, no CSP change, and no duplicate task-list logic;
- the same parse is used to validate the result before writing.

#### Packaging (pinned to the published release)

The first usable release is **lutez v0.3.1** (published 2026-12-02), asset
`lutez-0.3.1-wasm32-freestanding.tar.gz`:

| field | value |
|---|---|
| release asset | `lutez-0.3.1-wasm32-freestanding.tar.gz` |
| asset size | 106,846 bytes |
| asset sha256 | `9ec181a3e6a0aeb2d2713245b0186c50e105693450f61e9efeda3ede9286d3c1` |
| `lutez.wasm` size | 243,720 bytes |
| `lutez.wasm` sha256 | `f729f57bcfcd6d747bd796f27a5066c7cb9901b22a4fb47cc25166ae44059afb` |
| library semantic version | 0.3.0 (`VERSION` and `lutez_version()`); the release tag is v0.3.1 |
| C/WASM ABI | 3 |
| AST wire format | 2 (`LUTEAST1`, 56-byte node records) |
| imports | none |

The release also carries `LICENSE`, `NOTICE`, `lutez.mjs`, `lutez.d.ts`, and
`VERSION`. **License:** Mulan Permissive Software License v2 (Mulan PSL v2), a
derived work of `88250/lute` (also Mulan PSL v2), not MIT. Preserve both
`LICENSE`/`NOTICE` and add the attribution to the project's third-party notices.

- Vendor `lutez.wasm`, `LICENSE`, `NOTICE`, and `VERSION` under
  `pkg/todomd/lutez/`; add `pkg/todomd/lutez/lock.json` with the release tag,
  asset URL/sha256, wasm sha256, and the ABI/wire versions above.
- Embed only `lutez.wasm` (`//go:embed lutez/lutez.wasm`); the license/notice
  stay beside the source.
- Add a build/CI test that hashes the embedded wasm against `lock.json`, asserts
  zero imports, `lutez_abi_version() == 3`, `lutez_wire_format_version() == 2`,
  and parses a fixture. Note that `lutez_version()` reports `0.3.0` even though
  the asset tag is v0.3.1; do not key compatibility checks on the tag string.
- The `pkg/todomd` interface stays in place for unit tests, but the real parser
  is the default: no fabricated release needed.

#### Runtime

- `pkg/todomd` owns one `wazero.Runtime` with a compilation cache (the same
  pattern as `pkg/vt`), one compiled module, and a mutex around parse
  instances. Lutez is reentrant; one instance plus a lock is enough for
  user-paced parses.
- ABI calls: `lutez_abi_version()`, `lutez_wire_format_version()`,
  `lutez_alloc/free`, `lutez_parse(ptr,len,0)`,
  `lutez_doc_ast(handle)` (packed `(ptr<<32)|len`), and
  `lutez_doc_free(handle)`. Error text comes from
  `lutez_last_error_ptr()` (packed ptr/len). The module has no imports.
- Decode wire format v2 (`LUTEAST1`, node stride 56, little-endian) into only
  the fields needed:
  - node type 8 (`NodeListItem`) and its raw span;
  - node type 100 (`NodeTaskListItemMarker`) and its marker ext byte;
  - parent/child/next links to associate the marker with the item and the first
    paragraph.
  Ignore every other node. The decoder must bounds-check before every read and
  reject unknown format versions. Raw spans are byte offsets into the original
  UTF-8, which is what the edit applier needs.
- Treat a parse error as a user-visible error (“TODO.md could not be parsed”),
  not an empty board, so a corrupt file is never silently overwritten.

#### Frontend fallback

The drawer needs no parser. If the embedded module is missing or fails the
verification/lock check, the server returns `503` with a clear message; the icon
can still appear (snapshot stat) but the drawer shows the error. Production
builds embed and verify the pinned artifact, so this is a broken-build state,
not a normal runtime mode.

### 4.4 Frontend

New files:

```
frontend/src/components/baikal/TodoDrawer.tsx
frontend/src/components/baikal/TodoBoard.tsx      // the card row, editing, actions
frontend/src/components/baikal/TodoSendDialog.tsx // edit + send with/without Enter
frontend/src/components/baikal/useBaikalTodo.ts   // fetch/save/conflict
frontend/src/components/baikal/useTodoHeight.ts   // 290px default/floor, drag, persistence
frontend/src/lib/baikalTodo.ts                    // pure model, labels, view order
```

**Pure model** (`lib/baikalTodo.ts`), testable under Node:

- `TodoStatus`, `TODO_STATUSES` in display order (Review→Blocked→Doing→Open→Done);
- `statusLabelKey(status)`, `statusTone(status)`;
- `filterTodos(items, {text, statuses})`; `defaultStatuses()` is the fresh
  board's filter (everything but Done), and an explicit empty set matches
  nothing;
- `orderTodos(items, mode: 'status' | 'file')`; view-only;
- `ticketNumber(ordinal)` → `#05`.

Do not put React or fetch in the pure module; `check-baikal.mjs` (or a sibling
`check-baikal-todo.mjs`) exercises the matrix.

**State hook** (`useBaikalTodo`):

- `GET` on open and on space change; 2 s `If-None-Match` poll while open plus a
  refresh on `visibilitychange`/focus;
- local optimistic updates with a save queue: status/text changes are debounced
  and sent as one POST; creates and deletes join the same batch;
- one in-flight POST at a time; a 409 reloads and shows the conflict banner;
- abort on unmount/space change.

**Panel wiring** (`BaikalPanel.tsx`):

- state: `todoSpaceId: string | null`; opening sets the active space and the
  drawer; closing clears it;
- render `<TodoDrawer>` before `<TabBar>` (the first row of `main`) when
  `todoSpaceId === activeSpaceId`;
- pass `hasTodo` through `SpaceList` and `CollapsedRail`; add
  `onOpenTodo(space)`;
- icon click must not trigger the space-row select/menu handlers
  (`stopPropagation`);
- the existing mobile sidebar auto-close still applies; opening TODO closes the
  floating list first;
- keep a ref to the active `BaikalTerm`: expose `sendText(text, run)` through
  `forwardRef`/`useImperativeHandle`, implemented by the existing `insert`
  helper (bracketed paste, optional carriage return). `TodoSendDialog` receives
  that callback plus the active tab's `observe` state; no parent-side socket
  access is added.

**Card styling** (design-system rules):

- Use the existing type scale (`text-sm` ticket text, `text-xs` labels,
  `text-[11px]` hints, `text-[10px]` ordinals/status chips).
- Use the shared materials: the drawer/header rail uses `glass-control`; ticket
  cards use the same translucent surface and border as other Baikal rows.
  The card's paper is the note extension's Post-it palette (one pastel per
  status, `#26241d` ink), and the status chip's fill is `dot` — the same class
  the status picker's menu entries show, so an indicator and the option it maps
  to are one colour by construction. Both come from the single
  `TODO_STATUS_TONE` map in `lib/baikalTodo.ts`; never hand-roll hex/rgba. Follow
  `.opencode/skills/suwu-tile-plugin-design/SKILL.md` §11 for materials and type.
- No controls in the tile's top-right toolbar zone; the drawer close button is
  at the right edge of the drawer header, below that zone.
- Every string goes through `baikal.todo.*` in `en.json` and `zh_CN.json`.

Suggested keys (final copy reviewed during implementation):

```
baikal.todo.open        "TODO.md"
baikal.todo.close       "Close TODO.md"
baikal.todo.emptyFile   "TODO.md has no task items"
baikal.todo.emptySpace  "No TODO.md in this space"
baikal.todo.newTicket   "New ticket"
baikal.todo.filter      "Filter tickets"
baikal.todo.saving      "Saving…"
baikal.todo.saved       "Saved"
baikal.todo.conflict    "TODO.md changed on disk. Reload to continue."
baikal.todo.parseFailed "TODO.md could not be parsed"
baikal.todo.send        "Send to terminal"
baikal.todo.sendTitle   "Send ticket"
baikal.todo.sendHint    "Edit before sending. Sending does not change TODO.md."
baikal.todo.sendWithEnter    "Send with Enter"
baikal.todo.sendWithoutEnter "Send without Enter"
baikal.todo.noTerminal       "Open a terminal tab first"
baikal.todo.readOnlyTerminal "This tab is read-only"
baikal.todo.terminalNotReady "The terminal is reconnecting"
baikal.todo.status.*    labels for open/doing/blocked/review/done
baikal.todo.viewByStatus "Status order"
baikal.todo.viewToFile  "File order"
```

### 4.5 Save debounce and coalescing

The byte-preservation rule applies to **what** a save writes. Debouncing applies
to **when** it writes; both are part of the contract.

- **Window.** A status or text change schedules a save after `300 ms` of idle
  (`TODO_SAVE_DEBOUNCE_MS`), with a maximum wait of `1500 ms` so continuous
  typing still checkpoints. Creates and deletes join the same pending batch.
- **Coalesce by item.** For each ticket id, keep only the latest `status`/`text`.
  A ticket edited three times before the window closes appears once in the POST.
  A create followed by edits is sent once as a create with the final text; a
  delete drops any pending update for that id.
- **One write at a time.** There is never more than one in-flight POST. Changes
  made while it runs stay pending and merge into the next batch; the next batch
  uses the `etag` returned by the previous one. No overlapping byte-range edits.
- **Flush points.** Flush immediately (cancel the timer) on: Enter/blur of the
  inline editor, closing the drawer, switching spaces/session, `visibilitychange`
  to hidden, and `pagehide`. A closing flush uses `fetch(..., { keepalive: true })`
  so a tab close still has a chance to persist; a failed flush leaves the local
  state and shows the conflict/error banner on return.
- **Reconcile, don't clobber.** A successful response replaces the server items
  and the `etag`, then re-applies any still-pending edits by id so a slow save
  cannot visibly revert newer typing. Ids that disappeared (external edit) are
  dropped with the conflict banner, not resurrected.
- **Conflict.** On `409`, stop the queue, do not retry automatically, show the
  current disk items and a Reload action. Reload discards local pending edits only
  after confirmation.
- **Empty batch.** A save with no changes is never sent (e.g. focus/blur without
  an edit).
- **Tests.** A pure save-queue reducer covers: coalescing by id, max-wait,
  create+edit, edit during in-flight, flush on close, conflict stop. The server
  still sees ordinary idempotent-ish batches and the per-path mutex; debounce is
  a client concern, not a reason to weaken the etag check.

---

## 5. Security and failure rules

- **No client paths.** Only `spaceId`; the server resolves `identityCwd` and the
  fixed name `TODO.md`.
- **No symlink escape.** `os.Root` at the space directory; reject `TODO.md` if it
  is not a regular file; do not follow a symlink out of the root.
- **Size/encoding.** 64 MiB maximum; invalid UTF-8 is an error, never rewritten.
- **Auth.** Same `validateRequest`/session handling as the rest of
  `/api/baikal/*`; no new unauthenticated route.
- **Only tasks change.** Bytes outside the updated marker/text spans and
  appended create lines are preserved exactly. A parser bug must not be able to
  rewrite prose.
- **Optimistic concurrency.** `baseEtag` is mandatory for updates/creates;
  mismatch is a 409, never a best-effort merge.
- **Atomic writes.** Temp file in the same directory, original mode, rename
  last. A crash leaves the old file intact.
- **No HTML injection.** Ticket text is rendered as text (or sanitized inline
  markdown if a renderer is added later); `TODO.md` content is untrusted.
- **Send is explicit and non-persistent.** Sending never writes `TODO.md`; it
  goes over the existing attach socket only. Observer tabs stay read-only, and
  only the user-chosen Enter variant executes the text.

---

## 6. Tests

Server (`pkg/todomd`):

- fixtures: prose/headings/ordinary lists ignored; fenced/indented code with
  task-looking lines ignored; nested lists and blockquotes; all six markers;
  unknown marker; CRLF; BOM; Unicode/trailing spaces; missing final newline;
  empty file.
- AST wire decoder: magic/version/stride checks; truncation/bounds; node
  traversal; marker ext byte.
- edit applier: status-only, text-only, both; create appends correctly after
  last task; delete removes the full item span (including continuation/nested
  lines) and leaves surrounding lines intact; edits preserve
  indentation/bullet/blockquote/trailing spaces; no reorder; multi-line text
  rejected; descending-range application.
- path rules: missing, directory, symlink, >64 MiB, non-UTF-8, `..` impossible.
- etag conflict and per-path serialisation.

Server (`pkg/server`):

- `GET`/`POST` auth, space resolution, missing space, `exists:false`;
- snapshot `hasTodo` true/false and the stat cache TTL;
- 409 response includes current items/etag;
- no write occurs on parse/validation failure.

Frontend (`frontend/scripts/check-baikal.mjs` or new check):

- status mapping and labels; filter by text/status; status-order vs file-order
  ordering, with Review leading; ordinal formatting; unknown marker fallback;
- height clamp/reset helper: the floor follows the measured chrome
  (`todoHeightFloor`), drag bounds, persisted value, and the default-status
  filter;
- save-queue reducer: coalescing by id, max-wait, create+edit, edit during
  in-flight, flush on close, stop on conflict;
- send payload builder: with/without carriage return, bracketed-paste path,
  no change for empty text;
- no React tests: the pure model is the contract, the drawer is verified
  manually with `pnpm dev`.

Manual checklist:

1. `TODO.md` with prose + code fence → only task cards appear.
2. Toggle every status; reload; file shows the expected markers; prose intact.
3. Edit ticket text with bold/links; file keeps inline markdown and other lines.
4. Create a ticket from the header; file appends once, correct marker. Delete a
   ticket with continuation/nested lines; only that item's lines disappear.
5. Type repeatedly in one ticket then stop: exactly one POST/write occurs; the
   header shows Saving… then Saved. Same for flipping several statuses quickly.
6. Switch between status order and file order; neither writes a reorder. Drag
   the bottom divider, reload, and confirm the height is restored; focus the
   divider, nudge with arrows, Enter resets, and dragging below the floor (the
   measured header + 246) snaps back — a full card is never clipped, on a wide
   tile and on a phone.
7. Send a ticket to the active terminal: edit the dialog text; “without Enter”
   leaves the text unexecuted, “with Enter” runs it; Esc sends nothing and
   `TODO.md` is unchanged. The button is disabled with no tab and on a
   read-only tab.
8. Edit `TODO.md` in a terminal while the drawer is open → 409 → reload.
9. Missing `TODO.md` → no icon; create by hand → icon appears on next snapshot.
10. Collapsed rail badge opens the drawer; it sits above the tab bar, closing it
    restores the tab bar and terminal height, and the terminal refits (no clipped
    rows).
11. Mobile shell: drawer full width, the card row scrolls, close and sidebar overlay
    behave.

---

## 7. Phases

0. **Pin lutez v0.3.1.** Vendor `lutez.wasm` + LICENSE/NOTICE/VERSION, add the
   SHA/ABI/wire lock, verify zero imports and the smoke parse, and add the
   third-party attribution.
1. **Read model.** `pkg/todomd` AST decode + task extraction + tests; `GET
   /api/baikal/todo`; snapshot `hasTodo`.
2. **Read-only drawer.** Snapshot icon, `TodoDrawer`, board/cards,
   filter/view-order, empty/error states, i18n, mobile layout.
3. **Writes and send.** POST updates, creates and deletes; etag/409, atomic
   write, optimistic save queue, conflict UI, and the send dialog over the
   existing attach socket; tests.
4. **Polish.** Collapsed-rail badge, polling/focus refresh, optional
   `Create TODO.md` space action, docs in `docs/BAIKAL.md`, screenshots, and
   the full check suite.

Each phase is independently shippable; the feature is invisible until phase 2
because the icon only appears once `hasTodo` is in the snapshot.

---

## 8. Resolved decisions

1. **Statuses** are plain **Open / Doing / Blocked / Review / Done / Cancelled**.
   Review is useful and stays; Cancelled is a second terminal state — `[-]`, the
   intent not to do the work — placed after Done and left unticked by default.
2. **Deletion is in scope.** The card menu deletes the whole task item (first
   line + continuation/nested lines) after confirmation. Drag-reorder is out;
   the view can be switched between status order and file order, and neither
   writes a reorder.
3. **Drawer height** starts at **290 px**; the floor follows the measured
   chrome (header + conflict banner) + 246, so a full card always fits whether
   the header wraps or not; remembered per tile, arrows nudge it, Enter resets.
4. **A new ticket starts in Review** (`+` writes `- [>]`), and the status
   filter is a multi-select that defaults to Review + Blocked + Doing + Open,
   with Done and Cancelled off; an empty selection shows nothing.
5. **Send content** is the stored ticket text (inline markdown included), edited
   in the dialog; no plain-text toggle in v1.
