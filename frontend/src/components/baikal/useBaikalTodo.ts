import { useCallback, useEffect, useMemo, useReducer, useRef, useState } from 'react';
import { authFetch } from '../../lib/api';
import {
  EMPTY_DRAFT,
  emptyDraft,
  isEmptyDraft,
  mergeDraft,
  rekey,
  subtract,
  TEMP_PREFIX,
  type PendingCreate,
  type TodoDraft,
  type TodoItem,
  type TodoPatch,
  type TodoStatus,
} from '../../lib/baikalTodo';

/** How often the open drawer re-reads TODO.md. The 2s poll is cheap because it
 *  is conditional: an unchanged file answers 304 and ships no body. */
const POLL_MS = 2000;

/** Coalesce a burst of polls (focus + visibility + interval) into one read. */
const SETTLE_MS = 120;

/** A save fires after 300 ms of quiet, but never later than 1500 ms after the
 *  first change, so continuous typing still checkpoints. */
const SAVE_DEBOUNCE_MS = 300;
const SAVE_MAX_WAIT_MS = 1500;

/** After a write, a poll that still carries the previous etag is a stale read,
 *  not somebody else editing the file. */
const WRITE_SETTLE_MS = 2000;

export type TodoSaveState = 'idle' | 'pending' | 'saving' | 'saved' | 'error' | 'conflict';

export interface BaikalTodoState {
  loading: boolean;
  /** Read errors: the board could not be loaded at all. */
  error: string | null;
  /** Write errors: the board stays on screen with the edits still local. */
  saveError: string | null;
  exists: boolean;
  /** Server truth. */
  items: TodoItem[];
  /** Server truth with the local draft applied — what the board draws. */
  visibleItems: TodoItem[];
  etag: string;
  path: string;
  busy: boolean;
  save: TodoSaveState;
  /** The file changed under us; the queue stopped and asks to reload. */
  conflict: boolean;
  refresh: (opts?: { force?: boolean }) => Promise<void>;
  updateItem: (id: string, patch: TodoPatch) => void;
  createItem: (text: string, status: TodoStatus) => void;
  deleteItem: (id: string) => void;
  /** Write now: Enter/blur in the editor, closing the board, page unload. */
  saveNow: () => void;
  retrySave: () => void;
  /** Drop the local draft and take the file as it is on disk. */
  reload: () => Promise<void>;
}

/**
 * The drawer's data and its debounced save queue.
 *
 * Edits are applied locally first (the board never waits for a round trip),
 * collected into one batch per space, and written after 300 ms of quiet with a
 * 1500 ms ceiling. One write is in flight at a time; anything typed while it
 * runs stays pending, is re-keyed onto the ids the save produced, and goes out
 * in the next batch. A 409 stops that space's queue and asks the user to
 * reload rather than merging blindly into a file somebody else changed.
 *
 * Drafts and etags are keyed by space so leaving a space mid-save can neither
 * lose the edits nor send them to the wrong directory.
 */
export function useBaikalTodo(
  spaceId: string | null,
  session: string | undefined,
): BaikalTodoState {
  const [items, setItems] = useState<TodoItem[]>([]);
  const [loading, setLoading] = useState(spaceId !== null);
  const [error, setError] = useState<string | null>(null);
  const [saveError, setSaveError] = useState<string | null>(null);
  const [exists, setExists] = useState(false);
  const [path, setPath] = useState('');
  const [busy, setBusy] = useState(false);
  const [save, setSave] = useState<TodoSaveState>('idle');
  const [conflict, setConflict] = useState(false);
  const [, bumpDraft] = useReducer((n: number) => n + 1, 0);

  const draftsRef = useRef(new Map<string, TodoDraft>());
  const etagsRef = useRef(new Map<string, string>());
  const conflictSpaces = useRef(new Set<string>());
  const readInFlight = useRef(false);
  const writeInFlight = useRef(false);
  const timerRef = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const firstPendingRef = useRef<number | null>(null);
  const lastWriteAtRef = useRef(0);
  const tmpCounter = useRef(0);
  const spaceRef = useRef(spaceId);
  const flushRef = useRef<((keepalive: boolean) => Promise<void>) | undefined>(undefined);

  spaceRef.current = spaceId;

  const draft = (spaceId && draftsRef.current.get(spaceId)) || EMPTY_DRAFT;

  const query = spaceId
    ? `?spaceId=${encodeURIComponent(spaceId)}${session ? `&session=${encodeURIComponent(session)}` : ''}`
    : '';

  const currentEtag = (spaceId && etagsRef.current.get(spaceId)) || '';

  // ── read ───────────────────────────────────────────────────────────────────

  const refresh = useCallback(
    async (opts?: { force?: boolean }) => {
      const target = spaceId;
      if (!target || readInFlight.current) return;
      readInFlight.current = true;
      setBusy(true);
      try {
        const headers: Record<string, string> = {};
        const etag = opts?.force ? '' : (etagsRef.current.get(target) ?? '');
        if (etag) headers['If-None-Match'] = etag;
        const response = await authFetch(`/api/baikal/todo${query}`, { headers });
        if (spaceRef.current !== target) return;
        if (response.status === 304) {
          setLoading(false);
          setError(null);
          return;
        }
        if (!response.ok) {
          const body = (await response.json().catch(() => ({}))) as { error?: string };
          setLoading(false);
          setError(body.error ?? `todo failed (${response.status})`);
          return;
        }
        const payload = (await response.json()) as {
          exists: boolean;
          etag?: string;
          path: string;
          items: TodoItem[];
        };
        const nextEtag = payload.etag ?? '';
        const previous = etagsRef.current.get(target) ?? '';
        // Somebody else wrote the file while we hold edits against the old one.
        // The save would 409 anyway; saying so now stops the user typing into a
        // draft that cannot be written. A poll that raced our own write still
        // carries the pre-write etag, so a recent write is not a conflict.
        const local = draftsRef.current.get(target);
        if (
          nextEtag !== previous &&
          local &&
          !isEmptyDraft(local) &&
          !writeInFlight.current &&
          Date.now() - lastWriteAtRef.current > WRITE_SETTLE_MS &&
          !conflictSpaces.current.has(target)
        ) {
          conflictSpaces.current.add(target);
          setConflict(true);
          setSave('conflict');
        }
        etagsRef.current.set(target, nextEtag);
        setItems(payload.items ?? []);
        setExists(payload.exists);
        setPath(payload.path);
        setLoading(false);
        setError(null);
      } catch (err) {
        if (spaceRef.current !== target) return;
        setLoading(false);
        setError(err instanceof Error ? err.message : 'todo failed');
      } finally {
        readInFlight.current = false;
        setBusy(false);
      }
    },
    [query, spaceId],
  );

  // ── write ──────────────────────────────────────────────────────────────────

  const flushOne = useCallback(async (target: string, keepalive: boolean): Promise<void> => {
    const batch = draftsRef.current.get(target);
    if (!batch || isEmptyDraft(batch) || conflictSpaces.current.has(target)) return;
    if (writeInFlight.current) return;

    writeInFlight.current = true;
    firstPendingRef.current = null;
    const isCurrent = spaceRef.current === target;
    if (isCurrent) {
      setSave('saving');
      setSaveError(null);
    }

    const body = {
      spaceId: target,
      baseEtag: etagsRef.current.get(target) ?? '',
      updates: [...batch.updates].map(([id, patch]) => ({ id, ...patch })),
      creates: batch.creates.map((create) => ({ text: create.text, status: create.status })),
      deletes: [...batch.deletes],
    };

    try {
      const response = await authFetch('/api/baikal/todo', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        cache: 'no-store',
        keepalive,
        body: JSON.stringify(body),
      });
      lastWriteAtRef.current = Date.now();

      if (response.status === 409) {
        const payload = (await response.json().catch(() => ({}))) as {
          etag?: string;
          items?: TodoItem[];
        };
        conflictSpaces.current.add(target);
        if (spaceRef.current === target) {
          if (payload.items) setItems(payload.items);
          setConflict(true);
          setSave('conflict');
        }
        return;
      }
      if (!response.ok) {
        const payload = (await response.json().catch(() => ({}))) as { error?: string };
        if (spaceRef.current === target) {
          setSaveError(payload.error ?? `save failed (${response.status})`);
          setSave('error');
        }
        return;
      }

      const payload = (await response.json()) as {
        etag: string;
        items: TodoItem[];
        remap?: Record<string, string>;
      };
      const remaining = subtract(draftsRef.current.get(target) ?? emptyDraft(), batch);
      const rekeyed = rekey(remaining, payload.remap ?? {}, payload.items);
      if (rekeyed.updates.size || rekeyed.creates.length || rekeyed.deletes.size) {
        draftsRef.current.set(target, rekeyed);
      } else {
        draftsRef.current.delete(target);
      }
      etagsRef.current.set(target, payload.etag);
      if (spaceRef.current === target) {
        setItems(payload.items);
        setSave('saved');
      }
      bumpDraft();
      // Whatever arrived while this write was in flight goes out next.
      if (draftsRef.current.size > 0) scheduleRef.current?.();
    } catch (err) {
      if (spaceRef.current === target) {
        setSaveError(err instanceof Error ? err.message : 'save failed');
        setSave('error');
      }
    } finally {
      writeInFlight.current = false;
    }
  }, []);

  const scheduleRef = useRef<(() => void) | undefined>(undefined);

  /** One write at a time: flush every space that has pending work, in turn. */
  const flushAll = useCallback(
    async (keepalive: boolean) => {
      if (writeInFlight.current) return;
      for (const key of [...draftsRef.current.keys()]) {
        if (writeInFlight.current) break;
        await flushOne(key, keepalive);
      }
    },
    [flushOne],
  );
  flushRef.current = flushAll;

  const schedule = useCallback(() => {
    if (draftsRef.current.size === 0) return;
    const now = Date.now();
    const first = firstPendingRef.current ?? now;
    firstPendingRef.current = first;
    const remaining = Math.max(0, SAVE_MAX_WAIT_MS - (now - first));
    const delay = Math.min(SAVE_DEBOUNCE_MS, remaining);
    if (timerRef.current !== undefined) clearTimeout(timerRef.current);
    timerRef.current = setTimeout(() => {
      timerRef.current = undefined;
      void flushAll(false);
    }, delay);
  }, [flushAll]);
  scheduleRef.current = schedule;

  const mutate = useCallback(
    (fn: (draft: TodoDraft) => TodoDraft) => {
      const target = spaceId;
      if (!target) return;
      const current = draftsRef.current.get(target) ?? emptyDraft();
      const next = fn(current);
      if (isEmptyDraft(next)) draftsRef.current.delete(target);
      else draftsRef.current.set(target, next);
      bumpDraft();
      // A conflicted space stays conflicted until the user reloads: new edits
      // are held locally and shown, but nothing is queued behind them.
      if (conflictSpaces.current.has(target)) {
        setSave('conflict');
        return;
      }
      setSave('pending');
      schedule();
    },
    [schedule, spaceId],
  );

  const updateItem = useCallback(
    (id: string, patch: TodoPatch) => {
      mutate((current) => {
        if (id.startsWith(TEMP_PREFIX)) {
          return {
            ...current,
            creates: current.creates.map((create) =>
              create.tmpId === id
                ? {
                    ...create,
                    ...(patch.text !== undefined ? { text: patch.text } : {}),
                    ...(patch.status !== undefined ? { status: patch.status } : {}),
                  }
                : create,
            ),
          };
        }
        const updates = new Map(current.updates);
        const merged: TodoPatch = { ...updates.get(id), ...patch };
        if (merged.status === undefined && merged.text === undefined) updates.delete(id);
        else updates.set(id, merged);
        // Editing and deleting one ticket in a batch is nonsense; the delete
        // is what the last click meant.
        const deletes = new Set(current.deletes);
        deletes.delete(id);
        return { ...current, updates, deletes };
      });
    },
    [mutate],
  );

  const createItem = useCallback(
    (text: string, status: TodoStatus) => {
      mutate((current) => {
        tmpCounter.current += 1;
        const create: PendingCreate = {
          tmpId: `${TEMP_PREFIX}${Date.now()}-${tmpCounter.current}`,
          text,
          status,
        };
        return { ...current, creates: [...current.creates, create] };
      });
    },
    [mutate],
  );

  const deleteItem = useCallback(
    (id: string) => {
      mutate((current) => {
        if (id.startsWith(TEMP_PREFIX)) {
          return { ...current, creates: current.creates.filter((c) => c.tmpId !== id) };
        }
        const updates = new Map(current.updates);
        updates.delete(id);
        const deletes = new Set(current.deletes);
        deletes.add(id);
        return { ...current, updates, deletes };
      });
    },
    [mutate],
  );

  const cancelTimer = useCallback(() => {
    if (timerRef.current !== undefined) {
      clearTimeout(timerRef.current);
      timerRef.current = undefined;
    }
    firstPendingRef.current = null;
  }, []);

  const saveNow = useCallback(() => {
    cancelTimer();
    void flushAll(false);
  }, [cancelTimer, flushAll]);

  const retrySave = useCallback(() => {
    if (conflictSpaces.current.has(spaceId ?? '')) return;
    void flushAll(false);
  }, [flushAll, spaceId]);

  const reload = useCallback(async () => {
    const target = spaceId;
    cancelTimer();
    if (target) {
      conflictSpaces.current.delete(target);
      draftsRef.current.delete(target);
    }
    bumpDraft();
    setConflict(false);
    setSaveError(null);
    setSave('idle');
    await refresh({ force: true });
  }, [cancelTimer, refresh, spaceId]);

  // ── lifecycle ──────────────────────────────────────────────────────────────

  // Switching spaces loads the new one. Nothing is cleared: the previous
  // space's draft and etag stay keyed to it, so an unfinished batch is written
  // to the directory it belongs to rather than dropped or misdirected.
  useEffect(() => {
    cancelTimer();
    if (!spaceId) {
      setItems([]);
      setExists(false);
      setPath('');
      setLoading(false);
      setError(null);
      setSave('idle');
      setSaveError(null);
      setConflict(false);
      return;
    }
    setSave(conflictSpaces.current.has(spaceId) ? 'conflict' : 'idle');
    setConflict(conflictSpaces.current.has(spaceId));
    setSaveError(null);
    setLoading(true);
    setError(null);
    void refresh();
    return cancelTimer;
  }, [spaceId, cancelTimer, refresh]);

  // The 2s conditional poll, plus a refresh when the tab comes back: a board
  // left open must notice an agent editing TODO.md in a terminal.
  useEffect(() => {
    if (!spaceId) return;
    let cancelled = false;
    let settle: ReturnType<typeof setTimeout> | undefined;
    const bump = () => {
      clearTimeout(settle);
      settle = setTimeout(() => {
        if (!cancelled) void refresh();
      }, SETTLE_MS);
    };
    const timer = setInterval(() => {
      if (!cancelled) void refresh();
    }, POLL_MS);
    const onVisible = () => {
      if (document.visibilityState === 'visible') bump();
    };
    window.addEventListener('focus', bump);
    document.addEventListener('visibilitychange', onVisible);
    return () => {
      cancelled = true;
      clearTimeout(settle);
      clearInterval(timer);
      window.removeEventListener('focus', bump);
      document.removeEventListener('visibilitychange', onVisible);
    };
  }, [spaceId, refresh]);

  // Leaving the page and hiding the tab are flush points; `keepalive` lets the
  // last batch ride out the unload instead of being dropped with the tab.
  useEffect(() => {
    const flushNow = (keepalive: boolean) => {
      cancelTimer();
      void flushRef.current?.(keepalive);
    };
    const onHide = () => {
      if (document.visibilityState === 'hidden') flushNow(true);
    };
    const onPageHide = () => flushNow(true);
    document.addEventListener('visibilitychange', onHide);
    window.addEventListener('pagehide', onPageHide);
    return () => {
      document.removeEventListener('visibilitychange', onHide);
      window.removeEventListener('pagehide', onPageHide);
      // Closing the drawer or unmounting the tile is a flush point too.
      flushNow(true);
    };
  }, [cancelTimer]);

  const visibleItems = useMemo(() => mergeDraft(items, draft), [items, draft]);

  return {
    loading,
    error,
    saveError,
    exists,
    items,
    visibleItems,
    etag: currentEtag,
    path,
    busy,
    save,
    conflict,
    refresh,
    updateItem,
    createItem,
    deleteItem,
    saveNow,
    retrySave,
    reload,
  };
}
