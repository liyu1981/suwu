import { useCallback, useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { cn } from '@/lib/utils';
import { SendIcon, TrashIcon } from '../icons';
import { Popover, PopoverContent, PopoverTrigger } from '../ui/popover';
import {
  groupByStatus,
  statusLabelKey,
  statusTone,
  ticketNumber,
  TODO_STATUSES,
  type TodoItem,
  type TodoStatus,
  type TodoViewMode,
} from '../../lib/baikalTodo';
import type { TodoPatch } from '../../lib/baikalTodo';

/**
 * The ticket board: lanes in status order, or one list in file order.
 *
 * Everything the drawer passes in is already filtered and ordered — this
 * component draws it and, when edits are wired up, collects them. Without the
 * optional callbacks it renders read-only, which is what the first shippable
 * slice of the drawer needs.
 */
export interface TodoBoardProps {
  items: readonly TodoItem[];
  mode: TodoViewMode;
  /** Shown when the filtered list is empty (a filter that matched nothing). */
  emptyText: string;
  onEdit?: (id: string, patch: TodoPatch) => void;
  /** Flush immediately: Enter/blur in the inline editor. */
  onCommit?: () => void;
  onCreate?: (status: TodoStatus) => void;
  onSend?: (item: TodoItem) => void;
  onDelete?: (id: string) => void;
  /** False when no terminal can accept the bytes; the menu says why. */
  canSend?: boolean;
  sendDisabledReason?: string | null;
}

export function TodoBoard({
  items,
  mode,
  emptyText,
  onEdit,
  onCommit,
  onCreate,
  onSend,
  onDelete,
  canSend = false,
  sendDisabledReason = null,
}: TodoBoardProps) {
  if (items.length === 0) {
    return (
      <div className="flex min-h-0 flex-1 items-center justify-center px-6 text-center text-[11px] text-white/35">
        {emptyText}
      </div>
    );
  }

  const shared = { onEdit, onCommit, onSend, onDelete, canSend, sendDisabledReason };

  if (mode === 'file') {
    return (
      <div className="min-h-0 flex-1 overflow-y-auto scrollbar-thin px-2 py-2">
        <ul className="flex flex-col gap-1">
          {items.map((item) => (
            <li key={item.id}>
              <TodoCard item={item} {...shared} />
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
          <Lane key={status} status={status} items={laneItems} onCreate={onCreate} {...shared} />
        ))}
      </div>
    </div>
  );
}

interface CardHandlers {
  onEdit?: (id: string, patch: TodoPatch) => void;
  onCommit?: () => void;
  onSend?: (item: TodoItem) => void;
  onDelete?: (id: string) => void;
  canSend: boolean;
  sendDisabledReason: string | null;
}

function Lane({
  status,
  items,
  onCreate,
  ...handlers
}: {
  status: TodoStatus;
  items: TodoItem[];
  onCreate?: (status: TodoStatus) => void;
} & CardHandlers) {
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
        {onCreate && (
          <button
            type="button"
            onClick={() => onCreate(status)}
            aria-label={t('baikal.todo.newTicket')}
            title={t('baikal.todo.newTicketHint')}
            className="grid h-5 w-5 shrink-0 place-items-center rounded text-white/40 transition hover:bg-white/10 hover:text-white"
          >
            +
          </button>
        )}
      </header>
      <div className="min-h-0 flex-1 overflow-y-auto scrollbar-thin px-1.5 py-1.5">
        <ul className="flex flex-col gap-1.5">
          {items.map((item) => (
            <li key={item.id}>
              <TodoCard item={item} {...handlers} />
            </li>
          ))}
        </ul>
      </div>
    </section>
  );
}

/** One ticket: number, editable text, status chip, and its actions. */
export function TodoCard({ item, ...handlers }: { item: TodoItem } & CardHandlers) {
  const { t } = useTranslation();
  const isTemp = item.id.startsWith('tmp-');
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState(item.text);
  const textareaRef = useRef<HTMLTextAreaElement>(null);

  // A freshly created ticket opens straight into its editor: an empty card
  // sitting on the board with no way to fill it in would be a dead end.
  useEffect(() => {
    if (isTemp) setEditing(true);
  }, [isTemp, item.id]);

  useEffect(() => {
    if (!editing) setDraft(item.text);
  }, [editing, item.text]);

  const commit = useCallback(() => {
    setEditing(false);
    if (draft !== item.text) handlers.onEdit?.(item.id, { text: draft });
    handlers.onCommit?.();
  }, [draft, handlers, item.id, item.text]);

  const cancel = useCallback(() => {
    setDraft(item.text);
    setEditing(false);
    // A ticket created and then abandoned should not linger as an empty card.
    if (isTemp && !item.text.trim()) handlers.onDelete?.(item.id);
  }, [handlers, isTemp, item.id, item.text]);

  return (
    <article className="group flex flex-col gap-1 rounded-[6px] border border-white/10 bg-white/[0.04] px-2 py-1.5 transition hover:bg-white/[0.07]">
      <div className="flex items-center gap-1.5">
        <span className="shrink-0 font-mono text-[10px] tabular-nums text-white/35">
          {ticketNumber(item.ordinal)}
        </span>
        <span className="min-w-0 flex-1" />
        <CardMenu {...handlers} item={item} />
      </div>

      {editing ? (
        <textarea
          ref={textareaRef}
          autoFocus
          rows={Math.min(6, Math.max(1, item.text.split('\n').length + 1))}
          value={draft}
          onChange={(event) => setDraft(event.target.value)}
          onKeyDown={(event) => {
            if (event.key === 'Enter' && !event.shiftKey) {
              event.preventDefault();
              commit();
            } else if (event.key === 'Escape') {
              event.preventDefault();
              cancel();
            }
          }}
          onBlur={commit}
          spellCheck={false}
          autoCapitalize="off"
          autoCorrect="off"
          aria-label={t('baikal.todo.editTicket')}
          className="w-full resize-none rounded-[4px] border border-sky-400/40 bg-black/40 px-1 py-0.5 text-sm leading-snug text-white outline-none"
        />
      ) : (
        <button
          type="button"
          onClick={() => handlers.onEdit && setEditing(true)}
          disabled={!handlers.onEdit}
          className="w-full whitespace-pre-wrap break-words rounded-[4px] px-1 py-0.5 text-left text-sm leading-snug text-white/85 transition hover:bg-white/[0.05] disabled:cursor-default"
        >
          {item.text || <span className="text-white/30">{t('baikal.todo.noText')}</span>}
        </button>
      )}

      <StatusPicker
        status={item.status}
        disabled={!handlers.onEdit}
        onPick={(status) => {
          handlers.onEdit?.(item.id, { status });
          handlers.onCommit?.();
        }}
      />
    </article>
  );
}

/** The status chip, which doubles as the menu that changes it. */
function StatusPicker({
  status,
  disabled,
  onPick,
}: {
  status: TodoStatus;
  disabled: boolean;
  onPick: (status: TodoStatus) => void;
}) {
  const { t } = useTranslation();
  const tone = statusTone(status);

  return (
    <Popover>
      <PopoverTrigger asChild>
        <button
          type="button"
          disabled={disabled}
          aria-label={t(statusLabelKey(status))}
          title={t('baikal.todo.changeStatus')}
          className={cn(
            'w-fit rounded-[4px] border px-1 py-px text-[10px] font-medium uppercase tracking-wide transition',
            tone.chip,
            disabled ? 'cursor-default opacity-70' : 'hover:brightness-125',
          )}
        >
          {t(statusLabelKey(status))}
        </button>
      </PopoverTrigger>
      <PopoverContent align="start" className="w-36 p-1">
        {TODO_STATUSES.map((option) => (
          <button
            key={option}
            type="button"
            onClick={() => onPick(option)}
            aria-pressed={option === status}
            className={cn(
              'flex w-full items-center gap-2 rounded-[4px] px-2 py-1 text-left text-xs transition',
              option === status ? 'bg-white/10 text-white' : 'text-white/70 hover:bg-white/[0.08]',
            )}
          >
            <span className={cn('h-1.5 w-1.5 shrink-0 rounded-full', statusTone(option).dot)} />
            {t(statusLabelKey(option))}
          </button>
        ))}
      </PopoverContent>
    </Popover>
  );
}

/** Send to the terminal, or delete — the two things a ticket can do to itself. */
function CardMenu({
  item,
  canSend,
  sendDisabledReason,
  onSend,
  onDelete,
}: {
  item: TodoItem;
  canSend: boolean;
  sendDisabledReason: string | null;
  onSend?: (item: TodoItem) => void;
  onDelete?: (id: string) => void;
}) {
  const { t } = useTranslation();
  const itemRef = useRef(item);
  itemRef.current = item;

  return (
    <Popover>
      <PopoverTrigger asChild>
        <button
          type="button"
          aria-label={t('baikal.todo.actions')}
          title={t('baikal.todo.actions')}
          className="grid h-5 w-5 shrink-0 place-items-center rounded text-white/35 transition hover:bg-white/10 hover:text-white/80"
        >
          ⋯
        </button>
      </PopoverTrigger>
      <PopoverContent align="end" className="w-48 p-1">
        <button
          type="button"
          disabled={!canSend || !onSend}
          title={canSend ? undefined : (sendDisabledReason ?? undefined)}
          onClick={() => onSend?.(itemRef.current)}
          className="flex w-full items-center gap-2 rounded-[4px] px-2 py-1 text-left text-xs text-white/75 transition hover:bg-white/[0.08] hover:text-white disabled:cursor-not-allowed disabled:opacity-40"
        >
          <SendIcon className="h-3 w-3" />
          {t('baikal.todo.send')}
        </button>
        <button
          type="button"
          disabled={!onDelete}
          onClick={() => onDelete?.(item.id)}
          className="flex w-full items-center gap-2 rounded-[4px] px-2 py-1 text-left text-xs text-white/75 transition hover:bg-red-500/15 hover:text-red-200 disabled:cursor-not-allowed disabled:opacity-40"
        >
          <TrashIcon className="h-3 w-3" />
          {t('baikal.todo.delete')}
        </button>
      </PopoverContent>
    </Popover>
  );
}
