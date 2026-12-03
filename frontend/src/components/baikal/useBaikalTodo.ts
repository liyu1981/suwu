import { useCallback, useEffect, useRef, useState } from 'react';
import { authFetch } from '../../lib/api';
import type { TodoItem } from '../../lib/baikalTodo';

/** How often the open drawer re-reads TODO.md. The 2s poll is cheap because it
 *  is conditional: an unchanged file answers 304 and ships no body. */
const POLL_MS = 2000;

/** Coalesce a burst of polls (focus + visibility + interval) into one read. */
const SETTLE_MS = 120;

export interface BaikalTodoState {
  loading: boolean;
  error: string | null;
  /** The space has a TODO.md (as opposed to the drawer failing to read it). */
  exists: boolean;
  items: TodoItem[];
  etag: string;
  path: string;
  /** True while a request is in flight, for the header indicator. */
  busy: boolean;
  refresh: (opts?: { force?: boolean }) => Promise<void>;
}

const EMPTY: BaikalTodoState = {
  loading: true,
  error: null,
  exists: false,
  items: [],
  etag: '',
  path: '',
  busy: false,
  refresh: async () => {},
};

/**
 * The drawer's data: fetched when a space's board is opened, then kept fresh
 * by a conditional 2s poll plus a refresh on focus.
 *
 * Passing `null` closes the board; the hook then stops polling and forgets the
 * previous space's items, so switching spaces can never show another directory's
 * tickets for a frame.
 */
export function useBaikalTodo(
  spaceId: string | null,
  session: string | undefined,
): BaikalTodoState {
  const [state, setState] = useState<Omit<BaikalTodoState, 'refresh'>>({
    loading: spaceId !== null,
    error: null,
    exists: false,
    items: [],
    etag: '',
    path: '',
    busy: false,
  });
  const inFlight = useRef(false);
  const etagRef = useRef('');
  const spaceRef = useRef(spaceId);
  spaceRef.current = spaceId;
  const sessionRef = useRef(session);
  sessionRef.current = session;

  const query = spaceId
    ? `?spaceId=${encodeURIComponent(spaceId)}${session ? `&session=${encodeURIComponent(session)}` : ''}`
    : '';

  const refresh = useCallback(
    async (opts?: { force?: boolean }) => {
      if (!spaceId) return;
      if (inFlight.current) return;
      inFlight.current = true;
      const spaceAtStart = spaceId;
      setState((prev) => ({ ...prev, busy: true }));
      try {
        const headers: Record<string, string> = {};
        const etag = opts?.force ? '' : etagRef.current;
        if (etag) headers['If-None-Match'] = etag;
        const response = await authFetch(`/api/baikal/todo${query}`, { headers });
        // A later space superseded this read: drop it rather than flashing the
        // previous directory's tickets into the new one.
        if (spaceRef.current !== spaceAtStart) return;
        if (response.status === 304) {
          setState((prev) => ({ ...prev, loading: false, error: null, busy: false }));
          return;
        }
        if (!response.ok) {
          const body = (await response.json().catch(() => ({}))) as { error?: string };
          setState((prev) => ({
            ...prev,
            loading: false,
            busy: false,
            error: body.error ?? `todo failed (${response.status})`,
          }));
          return;
        }
        const payload = (await response.json()) as {
          exists: boolean;
          etag?: string;
          path: string;
          items: TodoItem[];
        };
        etagRef.current = payload.etag ?? '';
        setState({
          loading: false,
          error: null,
          exists: payload.exists,
          items: payload.items ?? [],
          etag: payload.etag ?? '',
          path: payload.path,
          busy: false,
        });
      } catch (err) {
        if (spaceRef.current !== spaceAtStart) return;
        setState((prev) => ({
          ...prev,
          loading: false,
          busy: false,
          error: err instanceof Error ? err.message : 'todo failed',
        }));
      } finally {
        inFlight.current = false;
      }
    },
    [query, spaceId],
  );

  // Opening a space loads it; closing it forgets it. Forgetting matters: a
  // stale `exists` would keep the icon lit for a directory with no board.
  useEffect(() => {
    etagRef.current = '';
    if (!spaceId) {
      setState({
        loading: false,
        error: null,
        exists: false,
        items: [],
        etag: '',
        path: '',
        busy: false,
      });
      return;
    }
    setState({
      loading: true,
      error: null,
      exists: false,
      items: [],
      etag: '',
      path: '',
      busy: false,
    });
    void refresh();
  }, [spaceId, refresh]);

  // The 2s conditional poll, plus a refresh when the tab comes back: a board
  // left open must notice an agent editing TODO.md in a terminal.
  useEffect(() => {
    if (!spaceId) return;
    let cancelled = false;
    let settle: number | undefined;
    const bump = () => {
      window.clearTimeout(settle);
      settle = window.setTimeout(() => {
        if (!cancelled) void refresh();
      }, SETTLE_MS);
    };
    const tick = () => {
      if (!cancelled) void refresh();
    };
    const timer = window.setInterval(tick, POLL_MS);
    const onVisible = () => {
      if (document.visibilityState === 'visible') bump();
    };
    window.addEventListener('focus', bump);
    document.addEventListener('visibilitychange', onVisible);
    return () => {
      cancelled = true;
      window.clearTimeout(settle);
      window.clearInterval(timer);
      window.removeEventListener('focus', bump);
      document.removeEventListener('visibilitychange', onVisible);
    };
  }, [spaceId, refresh]);

  return { ...state, refresh };
}

export { EMPTY as EMPTY_BAIKAL_TODO };
