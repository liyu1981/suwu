import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  CommonTileContainer,
  useReportTileState,
  useTileSessionReady,
  useTileSessionState,
} from '../CommonTileContainer';
import { DENSE_TILE_BG } from '../../store/appearance';
import { useSidebarCollapse } from '../hooks/useSidebarCollapse';
import { useVerticalSplit, type VerticalSplit } from './useVerticalSplit';
import { authFetch, postJson } from '../../lib/api';
import { FONT_DEFAULT, clampFont } from '../../store/fonts';
import {
  closeTab,
  listAgents,
  openTab,
  sortSpaces,
  spaceColour,
  spaceInitial,
  statusTone,
  syncTabTitles,
  TONE_DOT,
  terminalLabel,
  terminalSubtitle,
  terminalTitle,
  type BaikalSpace,
  type BaikalTab,
  type BaikalTerminal,
} from '../../lib/baikal';
import { hostedByMobileShell, isTouchFirst } from '../../lib/mobile';
import { useBaikalData } from './useBaikalData';
import { AgentList } from './AgentList';
import { cn } from '@/lib/utils';
import { SpaceList } from './SpaceList';
import { TodoDrawer } from './TodoDrawer';
import { TabBar } from './TabBar';
import { BaikalTerm, type BaikalTermHandle } from './BaikalTerm';
import { PeekDialog } from './TerminalMenu';
import { paneIdFromLocation } from '../../lib/pane';
import { TodoListIcon } from '../icons';

/** Tabs of one space, with its own active tab. */
interface SpaceTabs {
  tabs: BaikalTab[];
  activeId: string;
}

interface BaikalSessionState {
  activeSpaceId?: string;
  spaces?: Record<string, SpaceTabs>;
  /** Spaces whose TODO strip is open — tracked one by one, so A can be open
   *  while B is closed and both survive a switch between them. */
  todoSpaces?: string[];
}

const EMPTY_SPACE_TABS: SpaceTabs = { tabs: [], activeId: '' };

/**
 * The Baikal tile: a herdr-core client.
 *
 * Left: spaces (directories) with their terminals, collapsible; selecting one
 * switches the tab strip on the right, as Herdr's TUI switches tabs with the
 * workspace. Only the tab on screen is mounted: a hidden xterm keeps parsing and
 * rendering every byte its agent writes, which is what made a tile with a dozen
 * tabs cost a core (§13.5 of the plan). Unmounting detaches the viewer, never the
 * program — and the next attach replays the core's scrollback, so a tab shows what
 * happened while it was away.
 *
 * Closing a tab ends the program; the × is the deliberate "stop this".
 *
 * `CommonTileContainer` *provides* the session-state context, so the page itself
 * is a thin wrapper: the workspace below is a child, and only there do
 * `useTileSessionState` / `useReportTileState` read the provider. A panel that
 * rendered the container *and* called those hooks read the default context
 * instead — `state: null, ready: false`, forever — which silently disabled the
 * tab persistence this tile needs.
 */
export function BaikalPanel() {
  return (
    <CommonTileContainer noPadding background={DENSE_TILE_BG}>
      <BaikalWorkspace />
    </CommonTileContainer>
  );
}

/** The panel itself: spaces, tabs, attached terminals, and every action on them. */
function BaikalWorkspace() {
  const { t } = useTranslation();
  const session = useMemo(() => {
    const value = new URLSearchParams(window.location.search).get('session');
    return value ?? undefined;
  }, []);

  const { snapshot, error, hint, loading, terminals, spaces, refresh } = useBaikalData(session);
  const saved = useTileSessionState<BaikalSessionState>();
  const sessionReady = useTileSessionReady();
  const report = useReportTileState();

  const [spaceTabs, setSpaceTabs] = useState<Record<string, SpaceTabs>>({});
  const [activeSpaceId, setActiveSpaceId] = useState('');
  const [creating, setCreating] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);
  const [peek, setPeek] = useState<BaikalTerminal | null>(null);
  const hydrated = useRef(false);
  /** Grid of the last terminal shown, so a new shell starts at that size. */
  const lastSize = useRef<{ cols: number; rows: number } | null>(null);
  /** Bumped whenever the user asks for a tab, so that tab's terminal takes the
   *  focus back: the click landed on a button, and typing should reach the shell
   *  — including when the tab was already the active one. */
  const [focusTick, setFocusTick] = useState(0);
  /** The attached terminal the TODO drawer's send action writes to. */
  const termRef = useRef<BaikalTermHandle>(null);
  const [readyTerminal, setReadyTerminal] = useState<string | null>(null);
  /** The space whose TODO.md board is open, or null when the drawer is closed. */
  const [openTodos, setOpenTodos] = useState<ReadonlySet<string>>(() => new Set());

  const sidebar = useSidebarCollapse('baikal');
  /** True inside the phone shell (or on a touch-first device): the expanded
   *  sidebar floats over the terminal instead of taking a column from it. */
  const mobile = useMemo(() => hostedByMobileShell() || isTouchFirst(), []);
  /** A phone should land on the terminal after choosing: close the floating
   *  sidebar once the selection has been applied. */
  const collapseForMobile = useCallback(() => {
    if (mobile && !sidebar.collapsed) sidebar.toggle();
  }, [mobile, sidebar.collapsed, sidebar.toggle]);
  const split = useVerticalSplit();
  /** The pane's tile font size, owned by the shell (same contract as /term). */
  const [fontSize, setFontSize] = useState(FONT_DEFAULT);
  const paneId = useMemo(() => paneIdFromLocation() || undefined, []);

  const orderedSpaces = useMemo(() => sortSpaces(spaces), [spaces]);
  const agents = useMemo(() => listAgents(terminals), [terminals]);
  const activeSpace = orderedSpaces.find((space) => space.id === activeSpaceId);
  const active = spaceTabs[activeSpaceId] ?? EMPTY_SPACE_TABS;
  const activeTab = active.tabs.find((tab) => tab.id === active.activeId);
  // The drawer belongs to the selected space: choosing another one closes it,
  // so a board is never left open showing a directory you navigated away from.
  // The board follows the selected space, and only if that space was left open:
  // switching to a1 shows A's tickets, to b1 shows nothing if B was closed, and
  // to b2 shows B's if it was left open.
  const todoSpace = openTodos.has(activeSpaceId)
    ? (orderedSpaces.find((space) => space.id === activeSpaceId) ?? null)
    : null;
  // Sending needs a live, writable terminal: no tab, an observer tab, or a
  // socket that is still connecting all disable the action, each with its own
  // reason so the menu can say which.
  const canSend = !!activeTab && !activeTab.observe && readyTerminal === activeTab.terminal;
  const sendDisabledReason = !activeTab
    ? t('baikal.todo.noTerminal')
    : activeTab.observe
      ? t('baikal.todo.readOnlyTerminal')
      : readyTerminal !== activeTab.terminal
        ? t('baikal.todo.terminalNotReady')
        : null;

  // Restore once, as soon as the WM has answered — an answer of `null` means
  // "nothing saved", which is not the same as "not answered yet" and must still
  // end the hydration: from then on this tile reports its state.
  useEffect(() => {
    if (hydrated.current || !sessionReady) return;
    hydrated.current = true;
    // The pills come from the server (below): localStorage is per browser, so
    // it was the wrong place for a list of terminals that live on the server.
    if (saved?.activeSpaceId) setActiveSpaceId(saved.activeSpaceId);
    // Which spaces have the strip open is a choice, so it travels with the
    // tabs and the active space rather than resetting on every reload or
    // focus-mode iframe recreation. An id that is not a string is dropped: this
    // is user-supplied storage, not a schema.
    if (Array.isArray(saved?.todoSpaces)) {
      setOpenTodos(new Set(saved.todoSpaces.filter((id) => typeof id === 'string')));
    }
  }, [saved, sessionReady]);

  // ── the shared pill list ─────────────────────────────────────────────────
  const savedRef = useRef(saved);
  savedRef.current = saved;
  const spaceTabsRef = useRef(spaceTabs);
  spaceTabsRef.current = spaceTabs;
  /** What the server last confirmed, so only a real edit is pushed. */
  const syncedTabs = useRef('');
  const tabsFetched = useRef(false);
  const serverHasTabs = useRef(false);
  const pushJson = useRef<string | null>(null);
  const pushTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const tabsQuery = session ? `?session=${encodeURIComponent(session)}` : '';

  const pushTabs = useCallback(() => {
    const json = pushJson.current;
    if (json === null) return;
    pushJson.current = null;
    if (pushTimer.current !== undefined) {
      clearTimeout(pushTimer.current);
      pushTimer.current = undefined;
    }
    void authFetch('/api/baikal/tabs', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      cache: 'no-store',
      keepalive: true,
      body: JSON.stringify({ session: session ?? '', spaces: spaceTabsRef.current }),
    })
      .then((res) => {
        if (res.ok) syncedTabs.current = json;
      })
      .catch(() => {
        // Offline: keep the payload pending so the next change retries rather
        // than silently believing the server has it.
        pushJson.current = json;
      });
  }, [session]);

  const schedulePush = useCallback(
    (json: string) => {
      pushJson.current = json;
      if (pushTimer.current !== undefined) clearTimeout(pushTimer.current);
      pushTimer.current = setTimeout(() => {
        pushTimer.current = undefined;
        pushTabs();
      }, 300);
    },
    [pushTabs],
  );

  // Read the shared strips once the WM has answered. A server that has never
  // stored this session (`exists: false`) is seeded from the local copy, so the
  // first device to load after this feature ships carries its own strip over
  // instead of showing an empty one — and a device with nothing to carry lets
  // the next one seed instead.
  useEffect(() => {
    if (!sessionReady) return;
    let cancelled = false;
    void (async () => {
      try {
        const res = await authFetch(`/api/baikal/tabs${tabsQuery}`);
        if (!res.ok || cancelled) return;
        const data = (await res.json()) as {
          spaces?: Record<string, SpaceTabs>;
          exists?: boolean;
        };
        if (cancelled) return;
        const server = data.spaces && typeof data.spaces === 'object' ? data.spaces : {};
        const local = savedRef.current?.spaces;
        const next =
          !data.exists && local && typeof local === 'object'
            ? (local as Record<string, SpaceTabs>)
            : server;
        serverHasTabs.current = data.exists === true;
        syncedTabs.current = JSON.stringify(next);
        tabsFetched.current = true;
        setSpaceTabs(next);
      } catch {
        // Offline: the local copy stays authoritative and nothing is pushed,
        // so a network blip cannot overwrite the server with an empty strip.
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [sessionReady, tabsQuery]);

  // Push only what changed, only after we know what the server had. An empty
  // strip is not pushed until the server has stored something: a device that
  // has no tabs must not beat a device that does to the first write.
  useEffect(() => {
    if (!tabsFetched.current) return;
    const json = JSON.stringify(spaceTabs);
    if (json === syncedTabs.current) return;
    if (!serverHasTabs.current && Object.keys(spaceTabs).length === 0) return;
    schedulePush(json);
  }, [spaceTabs, schedulePush]);

  // Leaving the page is a flush point; keepalive lets the last change ride out.
  useEffect(() => {
    const flush = () => {
      if (pushJson.current !== null) pushTabs();
    };
    window.addEventListener('pagehide', flush);
    return () => {
      window.removeEventListener('pagehide', flush);
      flush();
    };
  }, [pushTabs]);

  useEffect(() => {
    if (!hydrated.current) return;
    // `spaces` stays in the local copy too: it is what the seed reads on a
    // server that has never stored a strip, and what keeps the strip working
    // while offline.
    report({
      activeSpaceId,
      spaces: spaceTabs,
      todoSpaces: [...openTodos],
    });
  }, [activeSpaceId, spaceTabs, openTodos, report]);

  // The first space is selected when the snapshot arrives (or when the selected
  // one is gone: forgotten, or every terminal in it finished).
  useEffect(() => {
    if (!snapshot) return;
    if (orderedSpaces.some((space) => space.id === activeSpaceId)) return;
    setActiveSpaceId(orderedSpaces[0]?.id ?? '');
  }, [snapshot, orderedSpaces, activeSpaceId]);

  // Terminals that are gone lose their tab; titles follow their terminals. An
  // empty snapshot is a real answer — that is what a core restart looks like.
  useEffect(() => {
    if (!snapshot) return;
    const live = new Set(
      terminals.filter((terminal) => terminal.live).map((terminal) => terminal.address),
    );
    setSpaceTabs((prev) => {
      let changed = false;
      const next: Record<string, SpaceTabs> = {};
      for (const [spaceId, entry] of Object.entries(prev)) {
        const kept = entry.tabs.filter((tab) => live.has(tab.terminal));
        const retitled = syncTabTitles(kept, terminals);
        const activeId = retitled.some((tab) => tab.id === entry.activeId)
          ? entry.activeId
          : (retitled[0]?.id ?? '');
        if (kept.length !== entry.tabs.length || retitled !== kept || activeId !== entry.activeId) {
          changed = true;
        }
        if (retitled.length > 0) next[spaceId] = { tabs: retitled, activeId };
      }
      return changed ? next : prev;
    });
  }, [snapshot, terminals]);

  // The tile's font size comes from the shell, exactly as it does for a /term
  // pane: the same pane menu that sizes a terminal sizes these terminals. Until
  // the first message arrives the stored default is used.
  useEffect(() => {
    const onMsg = (event: MessageEvent) => {
      const data = event.data as { type?: string; fontSize?: number } | undefined;
      if (data?.type === 'tile-font-size' && typeof data.fontSize === 'number') {
        setFontSize(clampFont(data.fontSize));
      }
    };
    window.addEventListener('message', onMsg);
    // Ask on mount: the shell's broadcast can land before this listener exists.
    window.parent?.postMessage({ type: 'request-font-size', paneId: paneId ?? '' }, '*');
    return () => window.removeEventListener('message', onMsg);
  }, [paneId]);

  const upsertSpaceTabs = useCallback((spaceId: string, fn: (entry: SpaceTabs) => SpaceTabs) => {
    setSpaceTabs((prev) => ({
      ...prev,
      [spaceId]: fn(prev[spaceId] ?? EMPTY_SPACE_TABS),
    }));
  }, []);

  // A space with tabs always has one selected: if the id points at a tab that
  // is gone (pruned above, or restored state written by an older build), fall
  // back to the first instead of showing the empty picker under a full strip.
  useEffect(() => {
    if (activeTab || active.tabs.length === 0) return;
    upsertSpaceTabs(activeSpaceId, (entry) => ({ ...entry, activeId: entry.tabs[0].id }));
  }, [activeSpaceId, active, activeTab, upsertSpaceTabs]);

  /** Open a terminal as a tab of the space it belongs to, and select that space. */
  const open = useCallback(
    (terminal: BaikalTerminal, observe = false) => {
      const spaceId = terminal.spaceId || activeSpaceId;
      if (spaceId) setActiveSpaceId(spaceId);
      setFocusTick((n) => n + 1);
      upsertSpaceTabs(spaceId, (entry) => {
        const next = openTab(entry.tabs, terminal, observe);
        return { tabs: next.tabs, activeId: next.activeId };
      });
      collapseForMobile();
    },
    [activeSpaceId, collapseForMobile, upsertSpaceTabs],
  );

  /** Select a space; on a phone the floating list gets out of the way. */
  const selectSpace = useCallback(
    (space: BaikalSpace) => {
      setActiveSpaceId(space.id);
      collapseForMobile();
    },
    [collapseForMobile],
  );

  /** Select a space and open its TODO.md board above the tab bar. Opening one
   *  space's board never closes another's: each space keeps its own choice. */
  const openTodo = useCallback(
    (space: BaikalSpace) => {
      setActiveSpaceId(space.id);
      setOpenTodos((prev) => new Set(prev).add(space.id));
      collapseForMobile();
    },
    [collapseForMobile],
  );

  /** Close the board of the space that is on screen — the only one showing. */
  const closeTodo = useCallback(() => {
    const closing = activeSpaceId;
    setOpenTodos((prev) => {
      if (!prev.has(closing)) return prev;
      const next = new Set(prev);
      next.delete(closing);
      return next;
    });
  }, [activeSpaceId]);

  /** Create an empty TODO.md for a space that has none, then show its icon. */
  const createTodo = useCallback(
    async (space: BaikalSpace) => {
      try {
        await postJson('/api/baikal/todo', { spaceId: space.id, createFile: true });
      } catch (err) {
        setActionError(err instanceof Error ? err.message : 'create TODO.md failed');
      }
      // Refresh either way: the icon follows the file, not the request.
      await refresh();
    },
    [refresh],
  );

  // Closing a tab ends that terminal's program. Hiding a tab (switching space)
  // only detaches the view; the × is the deliberate "stop this" — so it kills the
  // terminal first and removes the tab, rather than leaving an orphan running in
  // the daemon with nothing pointing at it.
  const close = useCallback(
    async (id: string) => {
      const tab = (spaceTabs[activeSpaceId]?.tabs ?? []).find((candidate) => candidate.id === id);
      const terminal = tab
        ? terminals.find((candidate) => candidate.address === tab.terminal)
        : undefined;
      // Remove the tab in the same turn: the kill makes the core close the
      // stream, whose handler also prunes the tab, and both are idempotent.
      upsertSpaceTabs(activeSpaceId, (entry) => {
        const next = closeTab(entry.tabs, entry.activeId, id);
        return { tabs: next.tabs, activeId: next.activeId };
      });
      if (!terminal) return;
      try {
        // A terminal that ended between the snapshot and this click is already
        // what we wanted; only removing its record is left to do.
        if (terminal.live) {
          await postJson('/api/baikal/terminal', { action: 'kill', terminal: terminal.address });
        } else {
          await postJson('/api/baikal/terminal', { action: 'rm', terminal: terminal.address });
        }
      } catch {
        // Kill racing the program's own exit surfaces as EOF or "no such
        // terminal" — the tab is gone either way, so keep it quiet.
      }
      await refresh();
    },
    [activeSpaceId, refresh, spaceTabs, terminals, upsertSpaceTabs],
  );

  // "+ shell" starts a shell in the active space; a new space starts one in the
  // same directory, so the spaces you open sit next to each other.
  const newShell = useCallback(
    async (freshSpace = false) => {
      if (creating) return;
      setCreating(true);
      setActionError(null);
      try {
        // Create the shell at the size the pane will have. Core's default is
        // 200×120, and attaching a 30-row viewer then scrolls the first prompt
        // above the visible rows — the pane looks empty until a keypress.
        const size = lastSize.current ?? estimateGrid();
        const result = await postJson<{ terminal: string; spaceId: string; cwd: string }>(
          '/api/baikal/run',
          {
            cwd: activeSpace?.identityCwd ?? '',
            spaceId: freshSpace ? '' : (activeSpace?.id ?? ''),
            cols: size.cols,
            rows: size.rows,
          },
        );
        await refresh();
        setActiveSpaceId(result.spaceId);
        setFocusTick((n) => n + 1);
        upsertSpaceTabs(result.spaceId, (entry) => {
          const next = openTab(entry.tabs, {
            address: result.terminal,
            name: result.terminal,
            title: '',
            agent: '',
            cwd: result.cwd,
            state: 'live',
            live: true,
            createdMs: Date.now(),
            spaceId: result.spaceId,
          });
          return { tabs: next.tabs, activeId: next.activeId };
        });
        collapseForMobile();
      } catch (err) {
        setActionError(err instanceof Error ? err.message : 'run failed');
      } finally {
        setCreating(false);
      }
    },
    [activeSpace, collapseForMobile, creating, refresh, upsertSpaceTabs],
  );

  const runTerminalAction = useCallback(
    async (terminal: BaikalTerminal, action: 'kill' | 'rm') => {
      try {
        await postJson('/api/baikal/terminal', { action, terminal: terminal.address });
        await refresh();
      } catch (err) {
        setActionError(err instanceof Error ? err.message : `${action} failed`);
      }
    },
    [refresh],
  );

  const assign = useCallback(
    async (terminal: BaikalTerminal, spaceId: string) => {
      try {
        await postJson('/api/baikal/assign', { terminal: terminal.address, spaceId });
        await refresh();
      } catch (err) {
        setActionError(err instanceof Error ? err.message : 'assign failed');
      }
    },
    [refresh],
  );

  const renameSpace = useCallback(
    async (space: BaikalSpace, name: string) => {
      try {
        await postJson(
          '/api/baikal/space',
          name ? { spaceId: space.id, name } : { spaceId: space.id, clearName: true },
        );
        await refresh();
      } catch (err) {
        setActionError(err instanceof Error ? err.message : 'rename failed');
      }
    },
    [refresh],
  );

  const recolourSpace = useCallback(
    async (space: BaikalSpace, colour: string) => {
      try {
        await postJson('/api/baikal/space', { spaceId: space.id, colour });
        await refresh();
      } catch (err) {
        setActionError(err instanceof Error ? err.message : 'colour failed');
      }
    },
    [refresh],
  );

  const forgetSpace = useCallback(
    async (space: BaikalSpace) => {
      try {
        await postJson('/api/baikal/space', { spaceId: space.id, forget: true });
        await refresh();
      } catch (err) {
        setActionError(err instanceof Error ? err.message : 'forget failed');
      }
    },
    [refresh],
  );

  // Keyboard: Ctrl/Cmd+Alt+←/→ moves between the active space's tabs.
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (!(event.ctrlKey || event.metaKey) || !event.altKey) return;
      if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return;
      if (active.tabs.length < 2) return;
      event.preventDefault();
      event.stopPropagation();
      const index = active.tabs.findIndex((tab) => tab.id === active.activeId);
      const step = event.key === 'ArrowRight' ? 1 : -1;
      const next = active.tabs[(index + step + active.tabs.length) % active.tabs.length];
      if (next) {
        upsertSpaceTabs(activeSpaceId, (entry) => ({ ...entry, activeId: next.id }));
        setFocusTick((n) => n + 1);
      }
    };
    document.addEventListener('keydown', onKey, true);
    return () => document.removeEventListener('keydown', onKey, true);
  }, [active, activeSpaceId, upsertSpaceTabs]);

  const core = snapshot?.core;

  return (
    <div ref={sidebar.containerRef} className="flex h-full min-h-0 flex-col">
      <header className="flex h-8 shrink-0 items-center gap-2 border-b border-white/[0.06] px-2">
        <button
          type="button"
          onClick={sidebar.toggle}
          aria-expanded={!sidebar.collapsed}
          aria-label={t('baikal.toggleSpaces')}
          title={t('baikal.toggleSpaces')}
          className="-ml-1 grid h-6 w-6 shrink-0 place-items-center rounded text-white/45 transition hover:bg-white/10 hover:text-white/80"
        >
          {sidebar.collapsed ? '›' : '‹'}
        </button>
        <span className="text-base font-semibold tracking-wide text-white/60">
          {t('plugin.baikal')}
        </span>
        {core?.version && (
          <span className="truncate text-[11px] text-white/40">
            {t('baikal.coreVersion', { version: core.version })}
          </span>
        )}
      </header>

      <div className="relative flex min-h-0 flex-1">
        {!sidebar.collapsed && mobile && (
          <button
            type="button"
            tabIndex={-1}
            aria-label={t('baikal.toggleSpaces')}
            onClick={sidebar.toggle}
            className="absolute inset-0 z-10 bg-black/40"
          />
        )}
        {!sidebar.collapsed && (
          <aside
            ref={split.containerRef}
            className={cn(
              'flex shrink-0 flex-col border-r border-white/[0.06]',
              mobile ? 'absolute inset-y-0 left-0 z-20 w-[min(82%,18rem)] menu-glass' : 'w-56',
            )}
          >
            {/* Spaces on top, agents below, split 50/50 until the divider is
                  dragged: both are lists of the same thing at different stages
                  of wanting your attention. */}
            <div className="flex min-h-0 flex-col" style={{ flex: `0 0 ${split.ratio * 100}%` }}>
              <SpaceList
                spaces={spaces}
                unassigned={snapshot?.unassigned ?? []}
                activeSpaceId={activeSpaceId}
                activeTerminal={activeTab?.terminal}
                onSelectSpace={selectSpace}
                onOpenTodo={openTodo}
                onCreateTodo={(space) => void createTodo(space)}
                onOpen={open}
                onNewSpace={() => void newShell(true)}
                creating={creating}
                onAssign={(terminal, spaceId) => void assign(terminal, spaceId)}
                onKill={(terminal) => void runTerminalAction(terminal, 'kill')}
                onRemove={(terminal) => void runTerminalAction(terminal, 'rm')}
                onPeek={setPeek}
                onRename={(space, name) => void renameSpace(space, name)}
                onColour={(space, colour) => void recolourSpace(space, colour)}
                onForget={(space) => void forgetSpace(space)}
              />
            </div>
            <div
              {...split.handleProps}
              aria-label={t('baikal.resizeSplit')}
              title={t('baikal.resizeSplit')}
              className={cn(
                'group flex h-1.5 shrink-0 cursor-row-resize items-center justify-center border-y border-white/[0.06] transition',
                split.dragging ? 'bg-sky-400/20' : 'hover:bg-white/[0.06]',
              )}
            >
              <span
                className={cn(
                  'h-px w-6 rounded transition',
                  split.dragging ? 'bg-sky-300/70' : 'bg-white/15 group-hover:bg-white/30',
                )}
              />
            </div>
            <div className="flex min-h-0 flex-1 flex-col">
              <AgentList
                agents={agents}
                spaces={spaces}
                activeTerminal={activeTab?.terminal}
                onOpenAgent={(terminal) => open(terminal)}
              />
            </div>
          </aside>
        )}
        {sidebar.collapsed && !mobile && (
          <CollapsedRail
            spaces={orderedSpaces}
            agents={agents}
            activeSpaceId={activeSpaceId}
            activeTerminal={activeTab?.terminal}
            onSelectSpace={selectSpace}
            onOpenTodo={openTodo}
            onOpenAgent={open}
            onNewSpace={() => void newShell(true)}
            creating={creating}
            split={split}
          />
        )}

        <main className="flex min-w-0 flex-1 flex-col">
          {todoSpace && (
            <TodoDrawer
              space={todoSpace}
              session={session}
              onClose={closeTodo}
              onSendToTerminal={(value, withEnter) => termRef.current?.sendText(value, withEnter)}
              canSend={canSend}
              sendDisabledReason={sendDisabledReason}
            />
          )}
          <TabBar
            tabs={active.tabs}
            activeId={active.activeId}
            terminals={terminals}
            onSelect={(id) => {
              upsertSpaceTabs(activeSpaceId, (entry) => ({ ...entry, activeId: id }));
              setFocusTick((n) => n + 1);
            }}
            onClose={(id) => void close(id)}
            onNewShell={() => void newShell()}
            creating={creating}
          />

          <div className="relative min-h-0 flex-1">
            {/* Only the tab on screen is mounted. A hidden xterm is not free:
                it keeps parsing and rendering every byte its agent writes, so a
                tile with a dozen tabs spent a core and hundreds of megabytes on
                terminals nobody was looking at. Unmounting detaches the viewer;
                the next attach replays the core's scrollback, so a tab shows
                what happened while it was away. The program itself is not
                touched — it keeps running in the daemon, as before. */}
            {activeTab && (
              <div key={activeTab.id} className="absolute inset-0 p-1.5">
                <BaikalTerm
                  ref={termRef}
                  onSendReady={setReadyTerminal}
                  terminal={activeTab.terminal}
                  session={session}
                  observe={activeTab.observe}
                  focusToken={focusTick}
                  fontSize={fontSize}
                  onSize={(cols, rows) => {
                    lastSize.current = { cols, rows };
                  }}
                  onDetached={(ended) => {
                    // A program that ended has no tab left to show.
                    setSpaceTabs((prev) => {
                      const current = prev[activeSpaceId];
                      if (!current) return prev;
                      const kept = current.tabs.filter((candidate) => candidate.terminal !== ended);
                      if (kept.length === current.tabs.length) return prev;
                      const next = { ...prev };
                      if (kept.length === 0) delete next[activeSpaceId];
                      else next[activeSpaceId] = { tabs: kept, activeId: kept[0].id };
                      return next;
                    });
                  }}
                />
              </div>
            )}

            {!activeTab && (
              <Empty
                terminals={activeSpace?.terminals ?? terminals}
                onOpen={open}
                onNewShell={() => void newShell()}
                creating={creating}
              />
            )}
          </div>

          <PeekDialog terminal={peek} onClose={() => setPeek(null)} />

          {actionError && (
            <div className="shrink-0 border-t border-red-500/20 bg-red-500/10 px-2 py-1 text-[11px] text-red-300">
              {actionError}
            </div>
          )}

          {loading && !snapshot ? (
            <div className="pointer-events-none absolute inset-0 grid place-items-center text-[11px] text-white/40">
              {t('baikal.loading')}
            </div>
          ) : error && !snapshot ? (
            <div className="absolute inset-0 grid place-items-center px-6">
              <CoreError error={error} hint={hint} />
            </div>
          ) : null}
        </main>
      </div>
    </div>
  );
}

/**
 * The desktop sidebar after it folds away: one column of icons.
 *
 * The panel is still useful when you do not want to give it 224 px — spaces are
 * the top icon section, agents the bottom, and each icon carries its name,
 * counts and status in the native hover title. The divider between the sections
 * stays draggable, so the rail has the same proportions as the expanded panel.
 * Selecting a space only changes the tabs; the chevron in the header expands the
 * full list again.
 */
function CollapsedRail({
  spaces,
  agents,
  activeSpaceId,
  activeTerminal,
  onSelectSpace,
  onOpenTodo,
  onOpenAgent,
  onNewSpace,
  creating,
  split,
}: {
  spaces: BaikalSpace[];
  agents: BaikalTerminal[];
  activeSpaceId: string;
  activeTerminal?: string;
  onSelectSpace: (space: BaikalSpace) => void;
  onOpenTodo: (space: BaikalSpace) => void;
  onOpenAgent: (terminal: BaikalTerminal) => void;
  onNewSpace: () => void;
  creating?: boolean;
  split: VerticalSplit;
}) {
  const { t } = useTranslation();

  const spaceIcon = (space: BaikalSpace) => {
    const inSpace = agents.filter((agent) => agent.spaceId === space.id);
    const notable =
      inSpace.find((agent) => {
        const tone = statusTone(agent.status);
        return tone !== 'idle' && tone !== 'none';
      }) ?? inSpace[0];
    const tone = notable ? statusTone(notable.status) : null;
    const active = space.id === activeSpaceId;
    return (
      // Wrapped so the todo badge can sit on the corner without nesting a
      // button inside a button: the icon selects, the badge opens the board.
      <div key={space.id} className="relative shrink-0">
        <button
          type="button"
          onClick={() => onSelectSpace(space)}
          aria-label={space.name}
          title={t('baikal.railSpaceInfo', {
            name: space.name,
            terminals: space.terminals.length,
            agents: inSpace.length,
          })}
          className={cn(
            'grid h-8 w-8 place-items-center rounded-[6px] text-[10px] font-semibold text-black/70 transition',
            spaceColour(space.colour).dot,
            active ? 'ring-2 ring-white/45' : 'opacity-70 hover:opacity-100',
          )}
        >
          {spaceInitial(space.name)}
          {tone && (
            <span
              className={cn(
                'absolute -right-0.5 -top-0.5 h-2 w-2 rounded-full border border-black/50',
                TONE_DOT[tone],
              )}
            />
          )}
        </button>
        {space.hasTodo && (
          <button
            type="button"
            onClick={() => onOpenTodo(space)}
            aria-label={t('baikal.todo.open')}
            title={t('baikal.todo.open')}
            className="absolute -bottom-0.5 -right-0.5 grid h-3.5 w-3.5 place-items-center rounded-full border border-black/50 bg-sky-500 text-white transition hover:bg-sky-400"
          >
            <TodoListIcon className="h-2.5 w-2.5" />
          </button>
        )}
      </div>
    );
  };

  const agentIcon = (terminal: BaikalTerminal) => {
    const active = terminal.address === activeTerminal;
    return (
      <button
        key={`agent-${terminal.address}`}
        type="button"
        onClick={() => onOpenAgent(terminal)}
        aria-label={terminalTitle(terminal)}
        title={`${terminalTitle(terminal)} — ${terminalSubtitle(terminal)}`}
        className={cn(
          'relative grid h-8 w-8 shrink-0 place-items-center rounded-[6px] border text-[10px] transition',
          active
            ? 'border-white/30 bg-white/[0.12] text-white'
            : 'border-white/10 bg-white/[0.04] text-white/60 hover:bg-white/[0.08] hover:text-white',
        )}
      >
        {spaceInitial(terminalTitle(terminal))}
        <span
          className={cn(
            'absolute -bottom-0.5 -right-0.5 h-2 w-2 rounded-full border border-black/50',
            TONE_DOT[statusTone(terminal.status)],
          )}
        />
      </button>
    );
  };

  return (
    <aside
      ref={split.containerRef}
      className="flex w-12 shrink-0 flex-col items-center border-r border-white/[0.06] py-1"
      aria-label={t('baikal.spaces')}
    >
      {/* Same two sections as the expanded panel, at the same ratio. */}
      <div
        className="flex min-h-0 w-full flex-col items-center"
        style={{ flex: `0 0 ${split.ratio * 100}%` }}
      >
        <button
          type="button"
          onClick={onNewSpace}
          disabled={creating}
          aria-label={t('baikal.newSpace')}
          title={t('baikal.newSpaceHint')}
          className="mb-1 grid h-8 w-8 shrink-0 place-items-center rounded-[6px] border border-white/10 bg-white/[0.04] text-sm leading-none text-white/60 transition hover:bg-white/[0.08] hover:text-white disabled:opacity-40"
        >
          +
        </button>
        <div className="flex min-h-0 w-full flex-1 flex-col items-center gap-1 overflow-y-auto scrollbar-thin px-1">
          {spaces.map(spaceIcon)}
        </div>
      </div>

      <div
        {...split.handleProps}
        aria-label={t('baikal.resizeSplit')}
        title={t('baikal.resizeSplit')}
        className={cn(
          'group flex h-1.5 w-full shrink-0 cursor-row-resize items-center justify-center border-y border-white/[0.06] transition',
          split.dragging ? 'bg-sky-400/20' : 'hover:bg-white/[0.06]',
        )}
      >
        <span
          className={cn(
            'h-px w-6 rounded transition',
            split.dragging ? 'bg-sky-300/70' : 'bg-white/15 group-hover:bg-white/30',
          )}
        />
      </div>

      <div className="flex min-h-0 w-full flex-1 flex-col items-center gap-1 overflow-y-auto scrollbar-thin px-1 py-1">
        {agents.map(agentIcon)}
      </div>
    </aside>
  );
}

/**
 * The panel with no tab open in the selected space. "No terminals" and "no tab"
 * are different states, and the second is common on a phone where the space list
 * collapses — so it offers the terminals directly instead of only telling the
 * user to start a shell.
 */
function Empty({
  terminals,
  onOpen,
  onNewShell,
  creating,
}: {
  terminals: BaikalTerminal[];
  onOpen: (terminal: BaikalTerminal, observe: boolean) => void;
  onNewShell: () => void;
  creating: boolean;
}) {
  const { t } = useTranslation();
  const live = terminals.filter((terminal) => terminal.live).slice(0, 8);
  return (
    <div className="flex h-full flex-col items-center justify-center gap-3 px-6 text-center">
      <div>
        <div className="text-base font-semibold text-white/70">
          {live.length > 0 ? t('baikal.pickTerminal') : t('baikal.empty')}
        </div>
        <div className="mt-1 max-w-sm text-[11px] leading-relaxed text-white/35">
          {live.length > 0 ? t('baikal.pickTerminalHint') : t('baikal.emptyHint')}
        </div>
      </div>
      {live.length > 0 && (
        <div className="flex max-w-sm flex-wrap justify-center gap-1.5">
          {live.map((terminal) => (
            <button
              key={terminal.address}
              type="button"
              onClick={() => onOpen(terminal, false)}
              title={terminal.cwd}
              className="max-w-40 truncate rounded-[6px] border border-white/10 bg-white/[0.05] px-2 py-1 text-xs text-white/70 transition hover:bg-white/[0.10] hover:text-white"
            >
              {terminalLabel(terminal)}
            </button>
          ))}
        </div>
      )}
      <button
        type="button"
        onClick={onNewShell}
        disabled={creating}
        className="rounded-[6px] border border-white/10 bg-white/[0.05] px-3 py-1.5 text-xs font-medium text-white/75 transition hover:bg-white/[0.10] hover:text-white disabled:opacity-40"
      >
        {creating ? t('baikal.creating') : `+ ${t('baikal.newShell')}`}
      </button>
    </div>
  );
}

function CoreError({ error, hint }: { error: string; hint: string | null }) {
  const { t } = useTranslation();
  return (
    <div className="max-w-md rounded-[6px] border border-amber-500/20 bg-amber-500/5 p-4 text-center">
      <div className="text-xs font-semibold text-amber-300">{t('baikal.coreOffline')}</div>
      <p className="mt-1 break-words text-[11px] leading-relaxed text-white/50">{hint ?? error}</p>
    </div>
  );
}

/**
 * A grid guess for the first shell of a session, when no terminal has reported a
 * size yet. Monospace at the default 14 px is ~8.4×17 px per cell; the shell is
 * created at this size so its first prompt lands inside the visible rows, and the
 * real attach resizes it by at most a few cells.
 */
function estimateGrid(): { cols: number; rows: number } {
  const width = window.innerWidth || 800;
  const height = window.innerHeight || 600;
  const cols = Math.max(20, Math.floor((width - 240 - 12) / 8.4));
  const rows = Math.max(6, Math.floor((height - 32 - 36 - 24 - 12) / 17));
  return { cols, rows };
}
