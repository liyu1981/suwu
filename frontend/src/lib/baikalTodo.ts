/**
 * The Baikal TODO board model.
 *
 * `TODO.md` is the source of truth; everything here is a pure view of the
 * items the server parsed out of it. Keeping it free of React, fetch and i18n
 * means `scripts/check-baikal.mjs` can exercise the whole matrix under Node:
 * status vocabulary, filtering, view ordering, and the ticket numbers.
 */

/** One task-list item as `/api/baikal/todo` returns it. */
export interface TodoItem {
  /** `<rawStart>-<hash>`: stable for one version of the file. */
  id: string;
  /** 1-based position in file order; the number the card shows (#05). */
  ordinal: number;
  /** 1-based line of the item's first line. */
  line: number;
  status: TodoStatus;
  /** First line after the marker, inline markdown kept as written. */
  text: string;
}

/** The five statuses, in display order: Open → Done. */
export type TodoStatus = 'open' | 'doing' | 'blocked' | 'review' | 'done' | 'cancelled';

// Display order: Review leads (because `+` creates in Review and a new ticket is
// written at the head of the file), then the work still to be picked up, then
// Open, then Done — so the left of the strip is what is waiting on you and the
// right is what is finished.
export const TODO_STATUSES: readonly TodoStatus[] = [
  'review',
  'blocked',
  'doing',
  'open',
  'done',
  'cancelled',
];

/** Display order the two view modes use. */
export type TodoViewMode = 'status' | 'file';

/**
 * The i18n key for a status. The model never imports i18n, so callers translate
 * with `t(statusLabelKey(status))`; unknown statuses fall back to Open, which is
 * also what the server does with an unrecognised marker.
 */
export function statusLabelKey(status: TodoStatus): string {
  const key = (TODO_STATUSES as readonly string[]).includes(status) ? status : 'open';
  return `baikal.todo.status.${key}`;
}

/**
 * One emoji per status, read by the chip in the card header. They are not
 * translated — an unchecked box, arrows, a stop sign, eyes and a check mean the
 * same thing in every locale — so they live in the model beside the colours
 * rather than in a locale file.
 *
 *   open     not started
 *   doing    in progress
 *   blocked  stopped by something
 *   review   being looked at
 *   done     finished
 */
export const TODO_STATUS_EMOJI: Record<TodoStatus, string> = {
  open: '🔲', // the box nobody has ticked
  doing: '🔄', // work underway
  blocked: '⛔', // stopped by something
  review: '👀', // being looked at
  done: '✅', // ticked
  cancelled: '❌', // struck off: the work is not going to happen
};

/** The note extension's ink, for anything a card draws on paper. */
export const TODO_PAPER_INK = '#26241d';

/**
 * Chrome for the status chip on a paper card: a hairline and the ink. The
 * chip's *colour* comes from `dot` — the very class the status picker's menu
 * entries show — so an indicator and the option it stands for are the same
 * colour by construction rather than by coincidence.
 */
export const TODO_CHIP_ON_PAPER = 'border border-black/15 text-[#26241d]';

/**
 * The card papers: the note extension's five soft, low-chroma pastels
 * (`examples/extension/note/src/style.css`) — yellow, blue, orange, pink and
 * green — one per status, plus a warm grey for Cancelled, the single colour
 * outside that palette: struck-off work is inert, and grey next to Done's green
 * says so at a glance. Every card carries the same ink, so a status is the
 * card's colour and nothing on it has to be grey to be readable.
 *
 * `dot` stays on the dark Baikal palette because it is drawn in the status
 * picker's menu, which floats over the tile rather than over paper.
 */
export const TODO_STATUS_TONE: Record<TodoStatus, { dot: string; chip: string; paper: string }> = {
  open: {
    dot: 'bg-white/30',
    chip: TODO_CHIP_ON_PAPER,
    paper: 'bg-[#f7edc6]', // yellow
  },
  doing: {
    dot: 'bg-amber-400',
    chip: TODO_CHIP_ON_PAPER,
    paper: 'bg-[#d9e9f1]', // blue
  },
  blocked: {
    dot: 'bg-orange-400',
    chip: TODO_CHIP_ON_PAPER,
    paper: 'bg-[#f8e2c9]', // orange
  },
  review: {
    dot: 'bg-sky-400',
    chip: TODO_CHIP_ON_PAPER,
    paper: 'bg-[#f5dbe2]', // pink
  },
  done: {
    dot: 'bg-green-500',
    chip: TODO_CHIP_ON_PAPER,
    paper: 'bg-[#deecd4]', // green
  },
  cancelled: {
    dot: 'bg-slate-400',
    chip: TODO_CHIP_ON_PAPER,
    // The one card colour outside the note's five pastels: a warm grey for
    // work that was struck off. Inert, and unmistakable next to Done's green.
    paper: 'bg-[#e8e6e1]',
  },
};

/** Maps a status to the tone above, falling back to open. */
export function statusTone(status: TodoStatus) {
  return TODO_STATUS_TONE[status] ?? TODO_STATUS_TONE.open;
}

/** The status of a marker byte, mirroring pkg/todomd. */
export function statusForMarker(marker: string): TodoStatus {
  switch (marker) {
    case '/':
      return 'doing';
    case '!':
      return 'blocked';
    case '>':
      return 'review';
    case 'x':
    case 'X':
      return 'done';
    case '-':
      return 'cancelled';
    default:
      return 'open';
  }
}

/** The ticket number a card shows: `#05`. */
export function ticketNumber(ordinal: number): string {
  const n = Number.isFinite(ordinal) && ordinal > 0 ? Math.trunc(ordinal) : 0;
  return `#${String(n).padStart(2, '0')}`;
}

/**
 * The statuses a fresh board shows: every ticket but Done, so the list is what
 * is still in flight. Explicitly deselected statuses stay deselected — the
 * filter is a multi-select, not a fixed list, and this is only what you get
 * before you touch it.
 */
// Board order minus the two terminal states: Done is finished work and
// Cancelled is the intent not to do it, neither of which belongs in a list of
// what is still open.
export const TODO_STATUS_DEFAULT: readonly TodoStatus[] = ['review', 'blocked', 'doing', 'open'];

/** A fresh status filter. */
export function defaultStatuses(): Set<TodoStatus> {
  return new Set(TODO_STATUS_DEFAULT);
}

export interface TodoFilter {
  /** Case-insensitive substring over the ticket text. */
  text?: string;
  /** Statuses to show. Omitted means no status filter at all; a set — even an
   *  empty one — is taken literally, so clearing every status shows nothing
   *  rather than quietly showing everything. */
  statuses?: ReadonlySet<TodoStatus>;
}

/** Apply the text and status filters. Order is preserved. */
export function filterTodos(items: readonly TodoItem[], filter: TodoFilter = {}): TodoItem[] {
  const needle = (filter.text ?? '').trim().toLowerCase();
  const statuses = filter.statuses;
  return items.filter((item) => {
    if (statuses !== undefined && !statuses.has(item.status)) return false;
    if (!needle) return true;
    return item.text.toLowerCase().includes(needle);
  });
}

/**
 * Order the filtered items for the selected view.
 *
 * Both modes are display-only: neither ever rewrites TODO.md, which is why
 * file order is the identity here and status order is a stable sort on top.
 */
export function orderTodos(items: readonly TodoItem[], mode: TodoViewMode): TodoItem[] {
  const list = [...items];
  if (mode === 'file') return list;
  const rank = new Map(TODO_STATUSES.map((status, index) => [status, index]));
  return list.sort((a, b) => (rank.get(a.status) ?? 0) - (rank.get(b.status) ?? 0));
}

/** The status filter as a plain array, for localStorage round-trips. */
export function serializeStatuses(statuses: ReadonlySet<TodoStatus>): TodoStatus[] {
  return TODO_STATUSES.filter((status) => statuses.has(status));
}

/** Read back what `serializeStatuses` wrote, dropping anything unknown and
 *  returning board order so the result does not depend on how it was stored. */
export function parseStatuses(raw: unknown): Set<TodoStatus> {
  if (!Array.isArray(raw)) return new Set();
  return new Set(TODO_STATUSES.filter((status) => raw.includes(status)));
}

/**
 * The height the drawer opens at, and the base floor it cannot be dragged
 * below. The real floor is `todoHeightFloor(chrome)`: a card needs 224 px and
 * the chrome above and below it varies — the header is one line on a wide tile
 * and wraps on a narrow one, and the conflict banner adds a row. A single
 * number cannot cover both, so the caller measures its chrome and the floor
 * follows it.
 */
export const TODO_HEIGHT_DEFAULT = 290;

/** Base floor while the chrome is still being measured. */
export const TODO_HEIGHT_MIN = 290;

/** The card's own minimum: `w-56`, the 1:1 ticket. */
export const TODO_CARD_MIN = 224;

/** Padding around the row of cards (`py-2`) and the resize handle (`h-1.5`). */
export const TODO_ROW_PAD = 16;
export const TODO_HANDLE = 6;

/**
 * The smallest height at which a full card fits without a scrollbar:
 * chrome + card + row padding + handle.
 */
export function todoHeightFloor(chrome: number): number {
  const measured = Math.round(chrome) + TODO_CARD_MIN + TODO_ROW_PAD + TODO_HANDLE;
  return Math.max(TODO_HEIGHT_MIN, measured);
}

/** Clamp a dragged height into `todoHeightFloor(chrome)` … 70% of the area. */
export function clampTodoHeight(height: number, available: number, chrome = 0): number {
  const floor = todoHeightFloor(chrome);
  const max = Math.max(floor, Math.round(available * 0.7));
  if (!Number.isFinite(height)) return Math.max(TODO_HEIGHT_DEFAULT, floor);
  return Math.min(max, Math.max(floor, Math.round(height)));
}

/** Where the dragged height is remembered, per tile. */
export const TODO_HEIGHT_KEY = 'suwu.baikal.todo-height';

/** Read the stored height, falling back to the default when absent or broken. */
export function readTodoHeight(raw: string | null, chrome = 0): number {
  if (raw === null) return Math.max(TODO_HEIGHT_DEFAULT, todoHeightFloor(chrome));
  const value = Number(raw);
  if (!Number.isFinite(value) || value <= 0) {
    return Math.max(TODO_HEIGHT_DEFAULT, todoHeightFloor(chrome));
  }
  return clampTodoHeight(value, Number.POSITIVE_INFINITY, chrome);
}

// the save queue's pure half: draft, merge, confirm, re-key

/** Prefix for tickets that exist only in this browser until the server has
 *  written them. Server ids never start with it. */
export const TEMP_PREFIX = 'tmp-';

/** What one ticket changed. A nil field is left alone by the server. */
export interface TodoPatch {
  status?: TodoStatus;
  text?: string;
}

export interface PendingCreate {
  tmpId: string;
  text: string;
  status: TodoStatus;
}

/** Edits that have not been written yet, for one space. */
export interface TodoDraft {
  updates: Map<string, TodoPatch>;
  creates: PendingCreate[];
  deletes: Set<string>;
}

/** A stable empty draft: the default when a space has no pending edits. */
export const EMPTY_DRAFT: TodoDraft = { updates: new Map(), creates: [], deletes: new Set() };

export function emptyDraft(): TodoDraft {
  return { updates: new Map(), creates: [], deletes: new Set() };
}

export function isEmptyDraft(draft: TodoDraft): boolean {
  return draft.updates.size === 0 && draft.creates.length === 0 && draft.deletes.size === 0;
}

function samePatch(a: TodoPatch, b: TodoPatch): boolean {
  return a.status === b.status && a.text === b.text;
}

/** Server truth with the local draft laid over it: what the board shows. */
export function mergeDraft(items: readonly TodoItem[], draft: TodoDraft): TodoItem[] {
  const out: TodoItem[] = [];
  // A create is written at the head of the file (pkg/todomd's insertTarget), so
  // it has to be *shown* first too — otherwise the card would jump from the
  // right end of the row to the left the moment the save answers.
  for (const create of draft.creates) {
    out.push({
      id: create.tmpId,
      ordinal: 0,
      line: 0,
      status: create.status,
      text: create.text,
    });
  }
  for (const item of items) {
    if (draft.deletes.has(item.id)) continue;
    const patch = draft.updates.get(item.id);
    out.push(patch ? { ...item, ...patch } : item);
  }
  // While something is pending the numbers are re-derived from display order:
  // the new ticket is #01 and everything behind it shifts, which is exactly what
  // the file will say once the save lands. With nothing to insert the server's
  // ordinals already match the file, so they are left alone.
  if (draft.creates.length === 0) return out;
  return out.map((item, index) => ({ ...item, ordinal: index + 1 }));
}

/** Drop the entries a completed save has just confirmed. */
export function subtract(current: TodoDraft, sent: TodoDraft): TodoDraft {
  const updates = new Map<string, TodoPatch>();
  for (const [id, patch] of current.updates) {
    const confirmed = sent.updates.get(id);
    if (confirmed && samePatch(confirmed, patch)) continue;
    updates.set(id, patch);
  }
  const creates = current.creates.filter(
    (create) =>
      !sent.creates.some(
        (other) =>
          other.tmpId === create.tmpId &&
          other.text === create.text &&
          other.status === create.status,
      ),
  );
  const deletes = new Set([...current.deletes].filter((id) => !sent.deletes.has(id)));
  return { updates, creates, deletes };
}

/** Move surviving edits onto the ids the file now has. */
export function rekey(
  draft: TodoDraft,
  remap: Record<string, string>,
  items: readonly TodoItem[],
): TodoDraft {
  const present = new Set(items.map((item) => item.id));
  const updates = new Map<string, TodoPatch>();
  for (const [id, patch] of draft.updates) {
    // Deleting wins over an edit of the same ticket: the delete is what the
    // last click meant, and the ticket is gone from the file either way.
    if (draft.deletes.has(id)) continue;
    const next = remap[id] ?? id;
    if (present.has(next)) updates.set(next, patch);
  }
  const deletes = new Set<string>();
  for (const id of draft.deletes) {
    const next = remap[id] ?? id;
    // A deleted id has no mapping and no new item: the delete already landed.
    if (present.has(next)) deletes.add(next);
  }
  return { updates, creates: draft.creates, deletes };
}
