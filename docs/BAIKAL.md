# Baikal — the herdr-core tile

Baikal is a Suwu tile that is a client of **herdr-core** (`hc`), the daemon that
runs programs in terminals which outlive the viewer. Agents keep working when you
close the tab; you attach again where you left them.

![spaces on the left, one attached terminal per tab on the right]

```
+----------------------+---------------------------------------------+
| ‹ suwu-dev        2  | [ suwu-dev bash ] [ suwu-dev claude ] [ + ] |
|   ● claude  working  | +-----------------------------------------+ |
|   ○ bash             | |                                         | |
| ‹ tmp             1  | |        the attached terminal (xterm)    | |
|   ○ bash             | |                                         | |
+----------------------+---------------------------------------------+
```

## Spaces

A **space** is a group of terminals. Membership is a label, `space=<id>`, that
Baikal writes when it starts a shell; the **name** is not stored, it is derived
from the space's *first tab* — the terminal it opened first — and follows that
shell's directory as it changes, so `cd` renames the space. A later terminal in
the same space never renames it. The derivation follows the Herdr app's rules:

- inside a git repository: the repository's name;
- in the home directory: `~`;
- otherwise: the directory's name.

Renaming a space pins a custom name; clearing it goes back to that directory.

A terminal started outside Baikal (`hc run --bg claude` from a shell) has no
label: it appears under **Unassigned**, grouped by its directory, and can be moved
into a space from its ⋯ menu.

Spaces are listed in **creation order** — the oldest first, new ones appended —
and renaming never moves one. They are coloured from a hash of their id (`⋯` →
colour), so a space keeps its colour regardless of its name. The **+** beside the filter box opens a shell in a
**new** space, in the current space's directory.

Selecting a space (its name, not the ▾) switches the tab strip to that space's
terminals, the way Herdr's TUI switches tabs with the workspace. Terminals of the
other spaces stay attached — switching away only hides them.

The panel is split in two, the way Herdr's TUI is: **Spaces** on top and
**Agents** below, each labelled and each with its own scroll area. The divider
between them is dragged (or focused and nudged with the arrow keys, `Enter` back
to half); the position is remembered per tile.

**Agents** are the terminals that announced themselves over OSC 7501, most
actionable first (blocked, error, working, then the rest). A row shows the
program's own status word and message, and tapping it switches to that agent's
space and tab. A terminal that never reported, or whose program has ended, is not
an agent.

The panel is live: herdr-core reports a directory change within 500 ms and Suwu
forwards it over `/api/baikal/events` (server-sent events), so a space renames as
soon as its shell's `cd` completes instead of on the next poll. The poll remains as
a fallback for a dropped stream.

Font family and line height come from Appearance (the same settings the terminal
tile uses), and the pane's font size comes from the tile menu — a baikal terminal
is sized exactly like a `/term` pane.

## Tabs

A tab is one attached terminal. Opening one twice is impossible: the second open
activates the existing tab.

- **Closing a tab ends its program.** The × is the deliberate "stop this": it
  kills the terminal and drops the tab. Hiding is what *switching spaces* does —
  the attachment stays, the program keeps running, and coming back shows it again
  without a reattach. Use the terminal's ⋯ → **Peek** if you only want to look at a
  terminal that is running elsewhere.
- **Open read-only** attaches as an observer (`observe`): it never types and never
  changes the terminal's size, so you can watch an agent without disturbing it.
- **Peek** shows the last 200 lines of the screen as text, without attaching at
  all.
- If the connection drops (tunnel, server, core restart) the pane reattaches with
  backoff (2 s → 15 s) and says so; a program that exited stops the retrying.

`Ctrl`/`Cmd` + `Alt` + `←`/`→` moves between the active space's tabs.

The terminal's status bar carries the same tools as the shell tile — key chords,
frequent inputs, selection mode and reset — because an attached shell is a shell.
The scrollbar is hidden: the wheel and the keyboard reach the scrollback, and a
bar down the edge of a full-tile terminal is noise.

**Sync.** The pills are stored on the server (`GET`/`POST /api/baikal/tabs`),
not in the browser: every device is looking at the same terminals in the same
herdr-core, so a terminal opened on your phone shows up on your laptop instead of
living in that browser's `localStorage`. Each core session keeps its own list, so
`?session=foo` tabs never appear in the default session, and a strip that has
never been written is seeded from the local copy the first time a device loads —
a device with nothing to carry does not push an empty list over a device that
does. Last writer wins, written debounced (300 ms) and flushed on page unload.
Which space you are looking at, and whether its TODO strip is open, stay per
device: those are choices about where you are, not about what exists.

## Terminal and space actions

Terminal ⋯: open, open read-only, peek, move to another space, end program
(confirmed), remove a finished record.

Space ⋯: rename, colour, forget. Forgetting drops only the name and colour;
terminals keep running, and a space with no live terminal stops being listed.

## TODO.md

A space whose identity directory holds a `TODO.md` gets a checklist icon on its
row (and a badge on its icon when the panel is collapsed). Clicking it opens the
TODO strip at the top of the right panel, above the tab bar; the close button on
its right edge puts it away — and *which* spaces have it open is remembered with
the tile's tabs and active space, one switch per space: A open and B closed means
`a1` shows A's tickets while `b1` shows nothing, independently of each other. The
divider under it drags to resize — 290 px
to start, with a floor that follows the measured header (and the conflict
banner) plus the card's own minimum, so a full card always fits without a
scrollbar whether the header is one line or two. Remembered per tile.

Only **task list items** are tickets — prose, headings, code fences and ordinary
bullets are not. The statuses come from the marker inside the brackets, so the
file stays ordinary markdown for every other reader:

| marker | status |
|---|---|
| `[ ]` | Open |
| `[/]` | Doing |
| `[!]` | Blocked |
| `[>]` | Review |
| `[x]` | Done |
| `[-]` | Cancelled |

Any other marker is shown as Open and left alone until you pick a status.

**Editing.** Click a ticket's text to change it, click its chip to change the
status, use `⋯` to send it to the attached terminal or delete it, and `+` in the
header to add one — a new ticket lands in **Review**, because work is recorded
after it has been done. Tickets sit in a single row, left to right: a status is a
chip on the card, never a column, and a list longer than the strip scrolls
sideways under a thin scrollbar. The row shows two orders — status order, or
file order — and a filter: a text match plus a `Status 4/6 ▾` multi-select that
defaults to Review + Blocked + Doing + Open, with Done and Cancelled off. Both
are display-only and never reorder the file. The header is one flex-wrapping row of two groups:
identity and controls. A wide desktop tile puts them on a single line; a narrow
one (the phone shell, a narrow pane) moves the controls onto a second line as a
unit, so the filter, status filter, order, `+` and close always travel together.

A new ticket is written at the **head of the list** — before the first surviving
task — and shown first with the numbers already re-derived, so `+` gives you
`#01` without the card jumping when the save answers.

**Saving.** Edits are local first and written after 300 ms of quiet (1500 ms
ceiling), batched so a burst of typing is one write. Each write replaces only
the marker and text bytes of the tickets it touches: prose, code fences, list
styling, line endings and trailing spaces keep their bytes exactly. The file is
replaced atomically, and an etag check stops a save that would overwrite an edit
made elsewhere — the strip then shows *TODO.md changed on disk* and asks you to
reload rather than merging guesses.

**Sending.** `⋯ → Send to terminal` opens a dialog where the text can be edited
before it goes to the active tab, with or without a trailing Enter. Sending goes
over the existing attach socket and never writes `TODO.md`. It is disabled with
no tab open, on a read-only tab, and while a terminal reconnects.

**Security.** The browser never sends a path: the server resolves the space's
identity directory from the core and reads `<dir>/TODO.md` through an `os.Root`
anchored there, rejecting directories, symlinks, files over 64 MiB and invalid
UTF-8. Parsing runs server-side in the vendored lutez WASM module, so a file this
build cannot read is an error the strip shows, never a blank list that invites a
save.

Design details, API shapes and the test matrix live in
`docs/BAIKAL_TODO_PLAN.md`.

## `suwu hc`

Baikal needs `herdr-core`. Suwu resolves it, in order:

1. `$SUWU_HC_BIN`
2. `~/.suwu/bin/herdr-core` (the managed copy)
3. `herdr-core`, then `hc`, on `PATH`
4. the archive **embedded in release builds** (extracted to `~/.suwu/bin`,
   sha256-verified against `pkg/herdr/herdr-core-lock.json`)
5. the same pinned release, downloaded and verified

Then it execs it, so the whole CLI works through Suwu:

```sh
suwu hc --version
suwu hc server start
suwu hc ls --json
suwu hc run --bg --name claude --cwd ~/src/app claude
suwu hc attach claude        # hand the terminal to this shell
```

The managed copy lives in `$SUWU_VAR/bin` (default `~/.suwu/bin`) and is upgraded
in place when a release pins a new version.

## Core sessions

`?session=<name>` on the tile (or `HC_SESSION` in the server's environment)
selects a core session: separate terminals and state, useful for tests and for
keeping a set of work apart. Sessions are not a security boundary.

## Security

herdr-core listens on a local Unix socket with **no API password**: anyone who can
run a client as your account can run programs and read files. Suwu is that client
— the browser never talks to the socket. The ticket's endpoints
(`/api/baikal/*`, `/ws/baikal/attach`) are behind Suwu's own session auth and
same-origin WebSocket checks, and terminal/session names are validated before they
reach core. Running core is equivalent to the shell Suwu already gives you.

## Troubleshooting

| Symptom | What it means |
|---|---|
| "herdr-core is not available" | No binary resolved and no embedded/downloadable release. Install `hc` (https://herdr.dev/core/) or set `SUWU_HC_BIN`. |
| A space renamed itself | Its identity terminal changed directory. Rename the space to pin a name. |
| Closing a tab did not stop the program | That is the design. Use ⋯ → **End program**. |
| "Reconnecting in Ns" | The line or the core went away; the pane retries with backoff. A core restart without `--keep` ends its programs, so those tabs close instead. |
| A terminal is missing from the list | It finished. `hc ls --all` still shows it; Baikal lists live terminals. |
| Peek is empty | The terminal is running a full-screen app; core only snapshots the screen for those in some states. |
