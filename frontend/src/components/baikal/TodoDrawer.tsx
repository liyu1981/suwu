import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import { useTranslation } from 'react-i18next';
import { cn } from '@/lib/utils';
import { CloseIcon, TodoListIcon } from '../icons';
import { TodoBoard } from './TodoBoard';
import { TodoSendDialog } from './TodoSendDialog';
import { StatusFilterMenu } from './StatusFilterMenu';
import { useBaikalTodo } from './useBaikalTodo';
import { useTodoHeight } from './useTodoHeight';
import {
  defaultStatuses,
  filterTodos,
  orderTodos,
  parseStatuses,
  serializeStatuses,
  TODO_STATUSES,
  type TodoItem,
  type TodoStatus,
  type TodoViewMode,
} from '../../lib/baikalTodo';
import type { BaikalSpace } from '../../lib/baikal';

/**
 * The TODO.md board for one space.
 *
 * It sits above the tab bar, so opening it pushes the terminal down and xterm
 * refits — the same contract as the soft-input panel. The height is draggable
 * and remembered; the board is filtered and ordered by the pure model in
 * `lib/baikalTodo`, and every edit goes through the debounced save queue in
 * `useBaikalTodo`.
 */
export interface TodoDrawerProps {
  space: BaikalSpace;
  session?: string;
  onClose: () => void;
  /** Send a ticket's text to the active terminal (the attach socket). */
  onSendToTerminal?: (text: string, withEnter: boolean) => void;
  canSend?: boolean;
  sendDisabledReason?: string | null;
}

/** Display configuration remembered per tile: which order, which statuses. */
const VIEW_KEY = 'suwu.baikal.todo-view';

interface StoredView {
  mode?: TodoViewMode;
  statuses?: string[];
}

function readView(): { mode: TodoViewMode; statuses: Set<TodoStatus> } {
  const fallback = { mode: 'status' as TodoViewMode, statuses: defaultStatuses() };
  try {
    const raw = window.localStorage.getItem(VIEW_KEY);
    if (!raw) return fallback;
    const parsed = JSON.parse(raw) as StoredView;
    // An empty or missing array is how the pre-multi-select build recorded
    // "no filter": read it as "untouched" rather than "nothing selected".
    const stored = Array.isArray(parsed.statuses) && parsed.statuses.length > 0;
    return {
      mode: parsed.mode === 'file' ? 'file' : 'status',
      statuses: stored ? parseStatuses(parsed.statuses) : defaultStatuses(),
    };
  } catch {
    return fallback;
  }
}

function writeView(mode: TodoViewMode, statuses: ReadonlySet<TodoStatus>): void {
  try {
    window.localStorage.setItem(
      VIEW_KEY,
      JSON.stringify({ mode, statuses: serializeStatuses(statuses) }),
    );
  } catch {
    // Private mode: the view resets on reload, which is harmless.
  }
}

export function TodoDrawer({
  space,
  session,
  onClose,
  onSendToTerminal,
  canSend = false,
  sendDisabledReason = null,
}: TodoDrawerProps) {
  const { t } = useTranslation();
  const todo = useBaikalTodo(space.id, session);
  const chromeRef = useRef<HTMLDivElement>(null);
  const [chrome, setChrome] = useState(0);
  // Measured before paint so the floor is right on the first frame: the header
  // is one line on a wide tile and wraps on a narrow one, and the conflict
  // banner adds a row, so the floor has to follow whatever is actually there.
  useLayoutEffect(() => {
    const el = chromeRef.current;
    if (!el) return;
    const measure = () => setChrome(el.getBoundingClientRect().height);
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => observer.disconnect();
  }, []);

  const { height, rootRef, handleProps, dragging } = useTodoHeight(t('baikal.todo.resize'), chrome);

  const stored = useMemo(readView, []);
  const [mode, setMode] = useState<TodoViewMode>(stored.mode);
  const [statuses, setStatuses] = useState<Set<TodoStatus>>(stored.statuses);
  const [text, setText] = useState('');
  const [sendItem, setSendItem] = useState<TodoItem | null>(null);
  /** Reload discards local edits, so it asks once before doing that. */
  const [confirmReload, setConfirmReload] = useState(false);
  const confirmTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);

  useEffect(() => () => clearTimeout(confirmTimer.current), []);

  const updateView = useCallback((nextMode: TodoViewMode, nextStatuses: Set<TodoStatus>) => {
    writeView(nextMode, nextStatuses);
    setMode(nextMode);
    setStatuses(nextStatuses);
  }, []);

  const toggleStatus = useCallback(
    (status: TodoStatus) => {
      const next = new Set(statuses);
      if (next.has(status)) next.delete(status);
      else next.add(status);
      updateView(mode, next);
    },
    [mode, statuses, updateView],
  );

  const showAllStatuses = useCallback(() => {
    updateView(mode, new Set(TODO_STATUSES));
  }, [mode, updateView]);

  const switchMode = useCallback(() => {
    updateView(mode === 'status' ? 'file' : 'status', statuses);
  }, [mode, statuses, updateView]);

  const filtered = useMemo(
    () => orderTodos(filterTodos(todo.visibleItems, { text, statuses }), mode),
    [todo.visibleItems, text, statuses, mode],
  );

  // Leaving the board is a flush point for the save queue; the hook already
  // flushes on unmount, this only closes the dialog state with it.
  useEffect(() => () => setSendItem(null), []);

  const doReload = useCallback(() => {
    if (!confirmReload) {
      setConfirmReload(true);
      clearTimeout(confirmTimer.current);
      confirmTimer.current = setTimeout(() => setConfirmReload(false), 3000);
      return;
    }
    clearTimeout(confirmTimer.current);
    setConfirmReload(false);
    void todo.reload();
  }, [confirmReload, todo]);

  const send = useCallback((item: TodoItem) => {
    setSendItem(item);
  }, []);

  // The four distinct empties: no board, a board with no tasks, a filter that
  // matched nothing, and a read failure. Collapsing them into one message hides
  // the one the user can actually act on.
  let body: ReactNode;
  if (todo.loading) {
    body = (
      <div className="grid min-h-0 flex-1 place-items-center text-[11px] text-white/40">
        {t('baikal.todo.loading')}
      </div>
    );
  } else if (todo.error) {
    body = (
      <div className="flex min-h-0 flex-1 flex-col items-center justify-center gap-2 px-6 text-center">
        <div className="text-sm font-semibold text-red-300">{t('baikal.todo.failed')}</div>
        <p className="max-w-md break-words text-[11px] leading-relaxed text-white/40">
          {todo.error}
        </p>
        <button
          type="button"
          onClick={() => void todo.refresh({ force: true })}
          className="rounded-[6px] border border-white/10 bg-white/[0.05] px-3 py-1 text-xs text-white/70 transition hover:bg-white/[0.10] hover:text-white"
        >
          {t('baikal.todo.retry')}
        </button>
      </div>
    );
  } else if (!todo.exists) {
    body = (
      <div className="flex min-h-0 flex-1 flex-col items-center justify-center gap-1.5 px-6 text-center">
        <div className="text-sm font-semibold text-white/70">{t('baikal.todo.noFile')}</div>
        <div className="max-w-md text-[11px] leading-relaxed text-white/35">
          {t('baikal.todo.noFileHint', { name: space.name })}
        </div>
      </div>
    );
  } else if (todo.items.length === 0) {
    body = (
      <div className="flex min-h-0 flex-1 flex-col items-center justify-center gap-1.5 px-6 text-center">
        <div className="text-sm font-semibold text-white/70">{t('baikal.todo.noTasks')}</div>
        <div className="max-w-md text-[11px] leading-relaxed text-white/35">
          {t('baikal.todo.noTasksHint')}
        </div>
      </div>
    );
  } else {
    body = (
      <TodoBoard
        items={filtered}
        emptyText={t('baikal.todo.noMatches')}
        onEdit={todo.updateItem}
        onCommit={todo.saveNow}
        onSend={send}
        onDelete={todo.deleteItem}
        canSend={canSend}
        sendDisabledReason={sendDisabledReason}
      />
    );
  }

  return (
    <div
      ref={rootRef}
      style={{ height }}
      className="flex shrink-0 flex-col border-b border-white/[0.06]"
    >
      {/* The chrome is measured (see the useLayoutEffect above): its height is
          what the drawer's height floor is built from, so a full card always
          fits whether this header wraps or not. */}
      <div ref={chromeRef} className="shrink-0 glass-control">
        {/* One header, wrapping: on a wide desktop tile the identity and the
            controls share a line, and below ~600px (the phone shell, a narrow
            pane) the controls wrap onto a second — without a breakpoint, so any
            tile width lands where it fits. The chrome is measured either way,
            so the strip's floor follows the height it actually takes. */}
        <header className="flex flex-wrap items-center gap-x-2 gap-y-1 px-2 py-1.5">
          <div className="flex h-7 min-w-0 flex-auto items-center gap-2">
            <TodoListIcon className="h-3.5 w-3.5 shrink-0 text-sky-300/80" />
            <span className="min-w-0 truncate text-xs font-semibold text-white/80">
              {space.name}
            </span>
            <span className="shrink-0 text-[10px] text-white/35">{t('baikal.todo.title')}</span>
            <span className="shrink-0 text-[10px] tabular-nums text-white/30">
              {t('baikal.todo.ticketCount', { count: todo.visibleItems.length })}
            </span>
            <SaveIndicator save={todo.save} error={todo.saveError} onRetry={todo.retrySave} />
            <span className="min-w-0 flex-1" />
          </div>

          {/* The controls travel as one group, so a wrap moves them together
              onto their own line rather than splitting the toolbar in half.
              min-w-0 lets the group shrink when that line is the narrow one. */}
          <div className="flex h-7 min-w-0 items-center gap-1.5">
            <input
              value={text}
              onChange={(event) => setText(event.target.value)}
              placeholder={t('baikal.todo.filter')}
              aria-label={t('baikal.todo.filter')}
              spellCheck={false}
              autoCapitalize="off"
              autoCorrect="off"
              className="h-7 min-w-0 flex-1 rounded-[6px] border border-white/10 bg-black/30 px-2 text-xs text-slate-100 placeholder:text-white/25 focus-visible:border-sky-400/50 focus-visible:outline-none"
            />

            <StatusFilterMenu
              statuses={statuses}
              onToggle={toggleStatus}
              onShowAll={showAllStatuses}
            />

            <button
              type="button"
              onClick={switchMode}
              title={t(mode === 'status' ? 'baikal.todo.viewToFile' : 'baikal.todo.viewByStatus')}
              className="h-7 shrink-0 rounded-[6px] border border-white/10 bg-white/[0.04] px-2 text-[10px] font-medium uppercase tracking-wide text-white/60 transition hover:bg-white/[0.08] hover:text-white"
            >
              {t(mode === 'status' ? 'baikal.todo.viewToFile' : 'baikal.todo.viewByStatus')}
            </button>

            <button
              type="button"
              onClick={() => todo.createItem('', 'review')}
              aria-label={t('baikal.todo.newTicket')}
              title={t('baikal.todo.newTicketHint')}
              className="grid h-7 w-7 shrink-0 place-items-center rounded-[6px] border border-white/10 bg-white/[0.04] text-sm leading-none text-white/60 transition hover:bg-white/[0.08] hover:text-white"
            >
              +
            </button>

            <button
              type="button"
              onClick={onClose}
              aria-label={t('baikal.todo.close')}
              title={t('baikal.todo.close')}
              className="grid h-7 w-7 shrink-0 place-items-center rounded-[6px] text-white/45 transition hover:bg-white/10 hover:text-white/80"
            >
              <CloseIcon className="h-3.5 w-3.5" />
            </button>
          </div>
        </header>

        {todo.conflict && (
          <div className="flex shrink-0 flex-wrap items-center gap-2 border-t border-amber-500/20 bg-amber-500/10 px-2 py-1 text-[11px] text-amber-200">
            <span className="min-w-0 flex-1">{t('baikal.todo.conflict')}</span>
            <button
              type="button"
              onClick={doReload}
              className="shrink-0 rounded-[4px] border border-amber-400/40 px-2 py-0.5 text-[11px] font-medium transition hover:bg-amber-400/20"
            >
              {confirmReload ? t('baikal.todo.reloadConfirm') : t('baikal.todo.reload')}
            </button>
          </div>
        )}
      </div>

      <div className="flex min-h-0 flex-1 flex-col">{body}</div>

      <div
        {...handleProps}
        className={cn(
          'group flex h-1.5 shrink-0 cursor-row-resize items-center justify-center border-t border-white/[0.06] transition',
          dragging ? 'bg-sky-400/20' : 'hover:bg-white/[0.06]',
        )}
      >
        <span
          className={cn(
            'h-px w-8 rounded transition',
            dragging ? 'bg-sky-300/70' : 'bg-white/15 group-hover:bg-white/30',
          )}
        />
      </div>

      <TodoSendDialog
        open={sendItem !== null}
        onOpenChange={(open) => {
          if (!open) setSendItem(null);
        }}
        text={sendItem?.text ?? ''}
        target={`${space.name} · ${sendItem ? ticketLabel(sendItem) : ''}`}
        onSend={(value, withEnter) => onSendToTerminal?.(value, withEnter)}
      />
    </div>
  );
}

function ticketLabel(item: TodoItem): string {
  return `#${String(item.ordinal).padStart(2, '0')}`;
}

/** "Saving…" / "Saved" / the write error with a Retry — never silent. */
function SaveIndicator({
  save,
  error,
  onRetry,
}: {
  save: ReturnType<typeof useBaikalTodo>['save'];
  error: string | null;
  onRetry: () => void;
}) {
  const { t } = useTranslation();

  if (save === 'error') {
    return (
      <span className="flex shrink-0 items-center gap-1 text-[10px] text-red-300">
        <span className="max-w-40 truncate" title={error ?? undefined}>
          {error ?? t('baikal.todo.saveFailed')}
        </span>
        <button
          type="button"
          onClick={onRetry}
          className="rounded-[3px] border border-red-400/40 px-1 py-px transition hover:bg-red-400/20"
        >
          {t('baikal.todo.retry')}
        </button>
      </span>
    );
  }
  if (save === 'saving') {
    return <span className="shrink-0 text-[10px] text-white/40">{t('baikal.todo.saving')}</span>;
  }
  if (save === 'saved') {
    return (
      <span className="shrink-0 text-[10px] text-emerald-300/70">{t('baikal.todo.saved')}</span>
    );
  }
  return null;
}
