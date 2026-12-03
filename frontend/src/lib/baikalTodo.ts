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

/** The five statuses, in board order: lanes run Open → Done. */
export type TodoStatus = 'open' | 'doing' | 'blocked' | 'review' | 'done';

export const TODO_STATUSES: readonly TodoStatus[] = ['open', 'doing', 'blocked', 'review', 'done'];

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
 * Semantic tone classes for a status, reusing the Baikal agent palette rather
 * than inventing colours: amber = in progress, orange = blocked, sky = review,
 * green = done, muted = open.
 */
export const TODO_STATUS_TONE: Record<TodoStatus, { dot: string; chip: string; lane: string }> = {
  open: {
    dot: 'bg-white/30',
    chip: 'border-white/15 bg-white/[0.06] text-white/60',
    lane: 'border-white/10',
  },
  doing: {
    dot: 'bg-amber-400',
    chip: 'border-amber-400/30 bg-amber-400/10 text-amber-200',
    lane: 'border-amber-400/25',
  },
  blocked: {
    dot: 'bg-orange-400',
    chip: 'border-orange-400/30 bg-orange-400/10 text-orange-200',
    lane: 'border-orange-400/25',
  },
  review: {
    dot: 'bg-sky-400',
    chip: 'border-sky-400/30 bg-sky-400/10 text-sky-200',
    lane: 'border-sky-400/25',
  },
  done: {
    dot: 'bg-green-500',
    chip: 'border-green-500/30 bg-green-500/10 text-green-200',
    lane: 'border-green-500/25',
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
    default:
      return 'open';
  }
}

/** The ticket number a card shows: `#05`. */
export function ticketNumber(ordinal: number): string {
  const n = Number.isFinite(ordinal) && ordinal > 0 ? Math.trunc(ordinal) : 0;
  return `#${String(n).padStart(2, '0')}`;
}

export interface TodoFilter {
  /** Case-insensitive substring over the ticket text. */
  text?: string;
  /** Statuses to show; an empty set means "no status filter" (show all). */
  statuses?: ReadonlySet<TodoStatus>;
}

/** Apply the text and status filters. Order is preserved. */
export function filterTodos(items: readonly TodoItem[], filter: TodoFilter = {}): TodoItem[] {
  const needle = (filter.text ?? '').trim().toLowerCase();
  const statuses = filter.statuses;
  return items.filter((item) => {
    if (statuses && statuses.size > 0 && !statuses.has(item.status)) return false;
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

/** Group items by status in board order, skipping statuses with no tickets. */
export function groupByStatus(
  items: readonly TodoItem[],
): { status: TodoStatus; items: TodoItem[] }[] {
  const buckets = new Map<TodoStatus, TodoItem[]>(TODO_STATUSES.map((s) => [s, []]));
  for (const item of items) {
    const bucket = buckets.get(item.status);
    if (bucket) bucket.push(item);
  }
  return TODO_STATUSES.map((status) => ({ status, items: buckets.get(status) ?? [] })).filter(
    (lane) => lane.items.length > 0,
  );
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

/** Clamp a dragged height into the plan's 160px … 70% of the content area. */
export function clampTodoHeight(height: number, available: number): number {
  const max = Math.max(160, Math.round(available * 0.7));
  if (!Number.isFinite(height)) return TODO_HEIGHT_DEFAULT;
  return Math.min(max, Math.max(160, Math.round(height)));
}

/** The height the drawer opens at. */
export const TODO_HEIGHT_DEFAULT = 250;

/** Where the dragged height is remembered, per tile. */
export const TODO_HEIGHT_KEY = 'suwu.baikal.todo-height';

/** Read the stored height, falling back to the default when absent or broken. */
export function readTodoHeight(raw: string | null): number {
  if (raw === null) return TODO_HEIGHT_DEFAULT;
  const value = Number(raw);
  if (!Number.isFinite(value) || value <= 0) return TODO_HEIGHT_DEFAULT;
  return Math.round(value);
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
  for (const item of items) {
    if (draft.deletes.has(item.id)) continue;
    const patch = draft.updates.get(item.id);
    out.push(patch ? { ...item, ...patch } : item);
  }
  let next = out.reduce((max, item) => Math.max(max, item.ordinal), 0);
  for (const create of draft.creates) {
    next += 1;
    out.push({
      id: create.tmpId,
      ordinal: next,
      line: 0,
      status: create.status,
      text: create.text,
    });
  }
  return out;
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
