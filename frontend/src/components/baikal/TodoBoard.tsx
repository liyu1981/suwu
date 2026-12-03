import { useTranslation } from 'react-i18next';
import { cn } from '@/lib/utils';
import {
  groupByStatus,
  statusLabelKey,
  statusTone,
  ticketNumber,
  type TodoItem,
  type TodoStatus,
  type TodoViewMode,
} from '../../lib/baikalTodo';

/**
 * The ticket board: lanes in status order, or one list in file order.
 *
 * Everything the drawer passes in is already filtered and ordered — this
 * component only draws it, so the pure model stays testable without React. It
 * renders no file/error states of its own: the drawer owns those, because it is
 * the thing that knows whether there is no board, no tasks, or no matches.
 */
export interface TodoBoardProps {
  items: readonly TodoItem[];
  mode: TodoViewMode;
  /** Shown when the filtered list is empty (a filter that matched nothing). */
  emptyText: string;
}

export function TodoBoard({ items, mode, emptyText }: TodoBoardProps) {
  if (items.length === 0) {
    return (
      <div className="flex min-h-0 flex-1 items-center justify-center px-6 text-center text-[11px] text-white/35">
        {emptyText}
      </div>
    );
  }

  if (mode === 'file') {
    return (
      <div className="min-h-0 flex-1 overflow-y-auto scrollbar-thin px-2 py-2">
        <ul className="flex flex-col gap-1">
          {items.map((item) => (
            <li key={item.id}>
              <TodoCard item={item} />
            </li>
          ))}
        </ul>
      </div>
    );
  }

  const lanes = groupByStatus(items);
  return (
    <div className="min-h-0 flex-1 overflow-x-auto overflow-y-hidden scrollbar-thin">
      <div className="flex h-full min-h-0 gap-2 px-2 py-2">
        {lanes.map(({ status, items: laneItems }) => (
          <Lane key={status} status={status} items={laneItems} />
        ))}
      </div>
    </div>
  );
}

function Lane({ status, items }: { status: TodoStatus; items: TodoItem[] }) {
  const { t } = useTranslation();
  const tone = statusTone(status);
  // The Done lane is the board's "pass": same material, stronger ring, so
  // finished work reads as a distinct rail without a second palette.
  const emphasised = status === 'done';

  return (
    <section
      aria-label={t(statusLabelKey(status))}
      className={cn(
        'flex w-56 shrink-0 flex-col rounded-[6px] border bg-white/[0.02]',
        tone.lane,
        emphasised && 'ring-1 ring-white/15',
      )}
    >
      <header className="flex h-7 shrink-0 items-center gap-1.5 border-b border-white/[0.06] px-2">
        <span className={cn('h-1.5 w-1.5 shrink-0 rounded-full', tone.dot)} />
        <span className="min-w-0 flex-1 truncate text-[10px] font-semibold uppercase tracking-wider text-white/55">
          {t(statusLabelKey(status))}
        </span>
        <span className="shrink-0 text-[10px] tabular-nums text-white/30">{items.length}</span>
      </header>
      <div className="min-h-0 flex-1 overflow-y-auto scrollbar-thin px-1.5 py-1.5">
        <ul className="flex flex-col gap-1.5">
          {items.map((item) => (
            <li key={item.id}>
              <TodoCard item={item} />
            </li>
          ))}
        </ul>
      </div>
    </section>
  );
}

/** One ticket: number, text, status chip. Read-only until the write phase. */
export function TodoCard({ item }: { item: TodoItem }) {
  const { t } = useTranslation();
  const tone = statusTone(item.status);

  return (
    <article
      className="flex flex-col gap-1 rounded-[6px] border border-white/10 bg-white/[0.04] px-2 py-1.5 transition hover:bg-white/[0.07]"
      title={`${ticketNumber(item.ordinal)} · ${t('baikal.todo.line', { line: item.line })}`}
    >
      <div className="flex items-center gap-1.5">
        <span className="shrink-0 font-mono text-[10px] tabular-nums text-white/35">
          {ticketNumber(item.ordinal)}
        </span>
        <span className="min-w-0 flex-1" />
        <span
          className={cn(
            'shrink-0 rounded-[4px] border px-1 py-px text-[10px] font-medium uppercase tracking-wide',
            tone.chip,
          )}
        >
          {t(statusLabelKey(item.status))}
        </span>
      </div>
      <p className="whitespace-pre-wrap break-words text-sm leading-snug text-white/85">
        {item.text || <span className="text-white/30">{t('baikal.todo.noText')}</span>}
      </p>
    </article>
  );
}
