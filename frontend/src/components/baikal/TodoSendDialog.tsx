import { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { hostedByMobileShell, isTouchFirst } from '../../lib/mobile';
import { Dialog, DialogContent, DialogTitle } from '../ui/dialog';

/**
 * Send a ticket's text to the attached terminal, with or without pressing
 * Enter for the user.
 *
 * The text is editable first: a ticket is prose, and what the shell should run
 * is often a trimmed version of it. Nothing is sent until a button is pressed,
 * and `Esc` closes without sending, so opening the dialog is never a commitment.
 * TODO.md is never touched from here — the dialog is a read of the ticket, not
 * an edit of it.
 *
 * On a keyboard, Ctrl/Cmd+Enter is the shortcut for the send buttons. A phone
 * has no Ctrl (and its Enter key must stay a plain newline while editing
 * prose), so there the shortcuts are off entirely and sending happens only
 * through the buttons.
 */
export interface TodoSendDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** The ticket text as stored, including inline markdown. */
  text: string;
  /** "space · tab (t7)" — where the bytes are going. */
  target: string;
  onSend: (text: string, withEnter: boolean) => void;
}

export function TodoSendDialog({ open, onOpenChange, text, target, onSend }: TodoSendDialogProps) {
  const { t } = useTranslation();
  const [value, setValue] = useState(text);
  // The same touch test the panel uses for its shell chrome: the phone shell,
  // or a device that is touch-first by capability.
  const touchFirst = useMemo(() => hostedByMobileShell() || isTouchFirst(), []);

  // Re-seed on every open: the ticket changes between invocations while the
  // dialog itself stays mounted.
  useEffect(() => {
    if (!open) return;
    setValue(text);
  }, [open, text]);

  const send = (withEnter: boolean) => {
    if (!value) return;
    onSend(value, withEnter);
    onOpenChange(false);
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="w-[min(92vw,32rem)]">
        <DialogTitle>{t('baikal.todo.sendTitle')}</DialogTitle>

        <div className="text-[11px] text-white/45">{target}</div>

        <textarea
          autoFocus
          rows={4}
          value={value}
          onChange={(event) => setValue(event.target.value)}
          onKeyDown={(event) => {
            // A phone's keyboard has no Ctrl, and its Enter must stay a plain
            // newline: on touch, sending is the buttons' job and this box has
            // no shortcut at all.
            if (touchFirst) return;
            // Plain Enter is a newline in the box: the user is editing here.
            // Ctrl/Cmd+Enter sends with Enter, +Shift sends without.
            if (event.key !== 'Enter' || !(event.ctrlKey || event.metaKey)) return;
            event.preventDefault();
            send(!event.shiftKey);
          }}
          spellCheck={false}
          autoCapitalize="off"
          autoCorrect="off"
          className="w-full resize-y rounded-[6px] border border-white/10 bg-black/30 px-2 py-1.5 font-mono text-sm leading-relaxed text-slate-100 focus-visible:border-sky-400/50 focus-visible:outline-none"
        />

        <div className="text-[11px] leading-relaxed text-white/35">{t('baikal.todo.sendHint')}</div>

        <div className="flex flex-wrap justify-end gap-2">
          <button
            type="button"
            onClick={() => send(false)}
            disabled={!value}
            className="rounded-[6px] border border-white/10 bg-white/[0.05] px-3 py-1.5 text-xs font-medium text-white/75 transition hover:bg-white/[0.10] hover:text-white disabled:opacity-40"
          >
            {t('baikal.todo.sendWithoutEnter')}
          </button>
          <button
            type="button"
            onClick={() => send(true)}
            disabled={!value}
            className="rounded-[6px] bg-sky-600/80 px-3 py-1.5 text-xs font-semibold text-white transition hover:bg-sky-500 disabled:opacity-40"
          >
            {t('baikal.todo.sendWithEnter')}
          </button>
        </div>
      </DialogContent>
    </Dialog>
  );
}
