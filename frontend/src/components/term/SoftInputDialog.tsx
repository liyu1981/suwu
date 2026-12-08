import { useTranslation } from 'react-i18next';
import { Dialog, DialogContent, DialogTitle } from '../ui/dialog';

/**
 * The soft keyboard's text entry, as a dialog instead of the one-line box that
 * used to sit in the key row.
 *
 * A phone keyboard over a single-line input leaves three or four words visible
 * and no room to see what you are editing; a dialog gives the line a full-width,
 * multi-line box. It lives in the bar's own state, so closing it keeps the draft
 * for the next time it opens.
 *
 * Sending closes it: the dialog covers the terminal, and watching the output is
 * what you sent it for. `Enter` sends, `Shift+Enter` adds a line — the same
 * split the snippet editor uses — and `Esc` or a tap outside dismisses without
 * sending anything.
 */
export interface SoftInputDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** The draft, owned by the bar so a closed dialog does not lose it. */
  value: string;
  onChange: (value: string) => void;
  /** The session is attached and accepting input. */
  enabled: boolean;
  /** Send the draft (an empty one is a bare Enter) and close. */
  onSend: () => void;
}

export function SoftInputDialog({
  open,
  onOpenChange,
  value,
  onChange,
  enabled,
  onSend,
}: SoftInputDialogProps) {
  const { t } = useTranslation();

  const send = () => {
    if (!enabled) return;
    onSend();
    onOpenChange(false);
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="w-[min(92vw,32rem)]">
        <DialogTitle>{t('softInput.dialogTitle')}</DialogTitle>
        <textarea
          autoFocus
          rows={5}
          value={value}
          disabled={!enabled}
          onChange={(event) => onChange(event.target.value)}
          onKeyDown={(event) => {
            if (event.key === 'Enter' && !event.shiftKey) {
              event.preventDefault();
              send();
            }
          }}
          placeholder={t('softInput.placeholder')}
          aria-label={t('softInput.placeholder')}
          enterKeyHint="send"
          autoComplete="off"
          autoCapitalize="off"
          autoCorrect="off"
          spellCheck={false}
          className="max-h-[50dvh] w-full resize-y rounded-[6px] border border-white/10 bg-black/40 px-2 py-1.5 font-mono text-sm leading-relaxed text-slate-100 placeholder:text-white/30 focus-visible:border-sky-400/50 focus-visible:outline-none"
        />
        <div className="text-[11px] leading-relaxed text-white/35">{t('softInput.hint')}</div>
        <div className="flex justify-end gap-2">
          <button
            type="button"
            onClick={() => onOpenChange(false)}
            className="rounded-[6px] border border-white/10 bg-white/[0.05] px-3 py-1.5 text-xs font-medium text-white/70 transition hover:bg-white/[0.10] hover:text-white"
          >
            {t('softInput.cancel')}
          </button>
          <button
            type="button"
            onClick={send}
            disabled={!enabled}
            className="rounded-[6px] bg-sky-600/80 px-3 py-1.5 text-xs font-semibold text-white transition hover:bg-sky-500 disabled:opacity-40"
          >
            {t('softInput.send')}
          </button>
        </div>
      </DialogContent>
    </Dialog>
  );
}
