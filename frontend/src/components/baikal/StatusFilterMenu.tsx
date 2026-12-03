import { useTranslation } from 'react-i18next';
import { cn } from '@/lib/utils';
import { CheckIcon } from '../icons';
import { Popover, PopoverContent, PopoverTrigger } from '../ui/popover';
import { statusLabelKey, statusTone, TODO_STATUSES, type TodoStatus } from '../../lib/baikalTodo';

/**
 * The status filter as one button with a multi-select dropdown.
 *
 * Five chips and a text filter and an order toggle and two buttons do not fit
 * on a phone — they were spilling over three header rows. One button carries
 * the count ("2/5") and the menu holds the five statuses as checkboxes, so the
 * header keeps its controls on a single line while the filter stays a
 * multi-select: any combination of Open + Doing + … is valid.
 */
export interface StatusFilterMenuProps {
  statuses: ReadonlySet<TodoStatus>;
  onToggle: (status: TodoStatus) => void;
  /** Put every status back — the escape hatch from an empty selection. */
  onShowAll: () => void;
}

export function StatusFilterMenu({ statuses, onToggle, onShowAll }: StatusFilterMenuProps) {
  const { t } = useTranslation();
  const selected = TODO_STATUSES.filter((status) => statuses.has(status)).length;

  return (
    <Popover>
      <PopoverTrigger asChild>
        <button
          type="button"
          aria-label={t('baikal.todo.statusFilter')}
          title={t('baikal.todo.statusFilterHint', {
            selected,
            total: TODO_STATUSES.length,
          })}
          className="flex h-7 shrink-0 items-center gap-1 rounded-[6px] border border-white/10 bg-white/[0.04] px-2 text-xs text-white/70 transition hover:bg-white/[0.08] hover:text-white"
        >
          {t('baikal.todo.statusFilter')}
          <span className="text-[10px] tabular-nums text-white/40">
            {selected}/{TODO_STATUSES.length}
          </span>
          <span className="text-[10px] text-white/40">▾</span>
        </button>
      </PopoverTrigger>
      <PopoverContent align="end" className="w-44 p-1">
        {TODO_STATUSES.map((status) => {
          const on = statuses.has(status);
          return (
            <button
              key={status}
              type="button"
              role="menuitemcheckbox"
              aria-checked={on}
              onClick={() => onToggle(status)}
              className={cn(
                'flex w-full items-center gap-2 rounded-[4px] px-2 py-1 text-left text-xs transition',
                on ? 'text-white' : 'text-white/45 hover:bg-white/[0.08] hover:text-white/70',
              )}
            >
              <span className={cn('h-1.5 w-1.5 shrink-0 rounded-full', statusTone(status).dot)} />
              <span className="min-w-0 flex-1 truncate">{t(statusLabelKey(status))}</span>
              {on && <CheckIcon className="h-3 w-3 shrink-0 text-sky-300" />}
            </button>
          );
        })}
        <div className="my-1 border-t border-white/[0.06]" />
        <button
          type="button"
          onClick={onShowAll}
          className="flex w-full items-center gap-2 rounded-[4px] px-2 py-1 text-left text-xs text-white/70 transition hover:bg-white/[0.08] hover:text-white"
        >
          <CheckIcon className="h-3 w-3 shrink-0 text-white/40" />
          {t('baikal.todo.showAllStatuses')}
        </button>
      </PopoverContent>
    </Popover>
  );
}
