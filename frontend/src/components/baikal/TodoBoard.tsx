import { useCallback, useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { cn } from '@/lib/utils';
import { SendIcon, TrashIcon } from '../icons';
import { Popover, PopoverContent, PopoverTrigger } from '../ui/popover';
import {
  statusLabelKey,
  TODO_STATUS_EMOJI,
  statusTone,
  ticketNumber,
  TODO_STATUSES,
  type TodoItem,
  type TodoStatus,
} from '../../lib/baikalTodo';
import type { TodoPatch } from '../../lib/baikalTodo';

/**
 * The ticket list: one card after another in a single row, left to right — no
 * lanes, no columns and no grouping by status.
 *
 * Statuses are not columns, they are a property of each ticket, so the chip on
 * the card says what a lane header used to. A list longer than the strip scrolls
 * sideways instead of stacking. Everything the drawer passes in is already
 * filtered and ordered, so the order toggle (open first, or file order) is the
 * only thing that decides where a ticket sits.
 */
export interface TodoBoardProps {
  items: readonly TodoItem[];
  /** Shown when the filtered list is empty (a filter that matched nothing). */
  emptyText: string;
  onEdit?: (id: string, patch: TodoPatch) => void;
  /** Flush immediately: Enter/blur in the inline editor. */
  onCommit?: () => void;
  onSend?: (item: TodoItem) => void;
  onDelete?: (id: string) => void;
  /** False when no terminal can accept the bytes; the menu says why. */
  canSend?: boolean;
  sendDisabledReason?: string | null;
}

export function TodoBoard({
  items,
  emptyText,
  onEdit,
  onCommit,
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

  // One row, left to right: cards never wrap, and a list longer than the strip
  // scrolls sideways under a thin scrollbar rather than stacking into columns.
  return (
    <div className="min-h-0 flex-1 overflow-auto scrollbar-thin px-2 py-2">
      <div className="flex items-start gap-2">
        {items.map((item) => (
          <TodoCard
            key={item.id}
            item={item}
            onEdit={onEdit}
            onCommit={onCommit}
            onSend={onSend}
            onDelete={onDelete}
            canSend={canSend}
            sendDisabledReason={sendDisabledReason}
          />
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

/** One ticket: number, editable text, status chip, and its actions. */
export function TodoCard({ item, ...handlers }: { item: TodoItem } & CardHandlers) {
  const { t } = useTranslation();
  const tone = statusTone(item.status);
  const isTemp = item.id.startsWith('tmp-');
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState(item.text);
  const textareaRef = useRef<HTMLTextAreaElement>(null);

  // A freshly created ticket opens straight into its editor: an empty card
  // sitting on the list with no way to fill it in would be a dead end.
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
    // 56 = the card's own width (w-56), so the minimum is a 1:1 ticket. It is a
    // *minimum*, not a fixed height: a long ticket wraps and grows past it.
    <article
      className={cn(
        'group flex w-56 min-h-56 shrink-0 flex-col gap-1.5 rounded-[6px] border border-black/10 px-2 py-1.5',
        'shadow-[0_8px_18px_rgba(0,0,0,0.28),0_1px_3px_rgba(0,0,0,0.2)] transition hover:shadow-[0_10px_22px_rgba(0,0,0,0.34)]',
        tone.paper,
        'text-[#26241d]',
      )}
    >
      <div className="flex shrink-0 items-center gap-1.5">
        <span className="shrink-0 font-mono text-[10px] tabular-nums text-[#26241d]/50">
          {ticketNumber(item.ordinal)}
        </span>
        <StatusPicker
          status={item.status}
          disabled={!handlers.onEdit}
          onPick={(status) => {
            handlers.onEdit?.(item.id, { status });
            handlers.onCommit?.();
          }}
        />
        <span className="min-w-0 flex-1" />
        <CardMenu {...handlers} item={item} />
      </div>

      {editing ? (
        <textarea
          ref={textareaRef}
          autoFocus
          rows={Math.min(10, Math.max(1, item.text.split('\n').length + 1))}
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
          className="w-full flex-1 resize-none rounded-[4px] border border-[#26241d]/40 bg-white/70 px-1 py-0.5 text-sm leading-snug text-[#26241d] outline-none"
        />
      ) : (
        // flex-col + justify-start: a button centres its content by default, and
        // this one fills the 1:1 card, so the text has to start at the top.
        // pre-wrap keeps the author's line breaks, break-words handles a word
        // longer than the card, and the card grows to fit whatever wraps out.
        <button
          type="button"
          onClick={() => handlers.onEdit && setEditing(true)}
          disabled={!handlers.onEdit}
          className="flex w-full flex-1 flex-col justify-start whitespace-pre-wrap break-words rounded-[4px] px-1 py-0.5 text-left text-sm leading-snug text-[#26241d] transition hover:bg-black/[0.05] disabled:cursor-default"
        >
          {item.text || <span className="text-[#26241d]/45">{t('baikal.todo.noText')}</span>}
        </button>
      )}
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
          // tone.dot is the fill: the same class the menu entries use, so the
          // indicator and the option it maps to read as one colour. The emoji
          // says what the word says, one size up so it stays legible at 10px.
          className={cn(
            'inline-flex w-fit items-center gap-1 rounded-[4px] px-1.5 py-0.5 text-[10px] font-medium uppercase tracking-wide transition',
            tone.dot,
            tone.chip,
            disabled ? 'cursor-default opacity-70' : 'hover:brightness-110',
          )}
        >
          <span aria-hidden className="text-[11px] leading-none">
            {TODO_STATUS_EMOJI[status]}
          </span>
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
          className="grid h-5 w-5 shrink-0 place-items-center rounded text-[#26241d]/45 transition hover:bg-black/10 hover:text-[#26241d]"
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
