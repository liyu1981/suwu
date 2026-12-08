import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { cn } from '@/lib/utils';
import {
  PAGE_DOWN_SEQUENCE,
  PAGE_UP_SEQUENCE,
  TAB_SEQUENCE,
  type SoftCursorDir,
  type SoftWheelDir,
  cursorSequence,
} from '../../lib/termSoftKeys';
import { SoftInputDialog } from './SoftInputDialog';

/**
 * The phone's terminal keypad.
 *
 * A soft keyboard has letters but no arrows, no PgUp/PgDn, no reliable Escape
 * and no wheel, which makes a shell prompt painful and a full-screen app (vim,
 * less, htop) barely usable. The status bar's keyboard button expands this panel
 * above it: a trigger that opens the text dialog, then the keys a phone lacks.
 *
 * Typing lives in a dialog rather than in this row. A single-line box over the
 * phone keyboard shows three words and no room to edit them, and it took height
 * away from the terminal to stay open; the dialog gets a full-width multi-line
 * box and gives the height back when it closes. The trigger sits exactly where
 * the box used to, so the row is the same shape it was.
 *
 * It is part of the tile, not of the shell, for two reasons: the panel takes
 * space from the terminal (so xterm refits and the PTY — or the attached core —
 * is told the new size, exactly as when a desktop window resizes), and the bytes
 * can go through the same door as typed keys (`term.input`), which keeps the
 * line recorder — and the shell's history — honest.
 *
 * The panel sits *below* the status bar and the parent animates its row from 0fr
 * to 1fr, so it grows downward out of the bottom edge while the terminal above it
 * gets shorter. Focus is the parent's job: it lands after the row has opened.
 */
export interface SoftInputBarProps {
  /** The session is attached and accepting input. */
  enabled: boolean;
  /** DECCKM: read from xterm at click time by the caller. */
  applicationCursorKeys: boolean;
  onSendText: (text: string) => void;
  onSendKeys: (bytes: string) => void;
  /**
   * Scroll one wheel notch. The caller decides between the mouse-wheel bytes and
   * xterm's own viewport scroll from `term.modes.mouseTrackingMode`, exactly as
   * a real wheel does.
   */
  onScrollWheel: (direction: SoftWheelDir) => void;
  onCollapse: () => void;
}

// 40 px, not 44: the keys live on two rows. Row one is the trigger plus the
// keys you reach for constantly (arrows, Tab) and row two the rest, so neither
// overflows a 390 px phone — the trigger is `w-32` and gives way (min 64 px)
// before anything has to wrap, and text keys grow to fit their label.
const keyBtn =
  'grid h-9 min-w-10 shrink-0 place-items-center rounded-[6px] border border-white/10 bg-white/5 px-1 text-xs font-medium text-slate-200 transition active:bg-white/20 disabled:opacity-30';

const CURSOR_LABEL: Record<SoftCursorDir, string> = {
  up: '↑',
  down: '↓',
  left: '←',
  right: '→',
};

export function SoftInputBar({
  enabled,
  applicationCursorKeys,
  onSendText,
  onSendKeys,
  onScrollWheel,
  onCollapse,
}: SoftInputBarProps) {
  const { t } = useTranslation();
  const [value, setValue] = useState('');
  const [dialogOpen, setDialogOpen] = useState(false);

  const send = () => {
    if (!enabled) return;
    const text = value;
    if (text.length === 0) {
      // An empty draft is a bare Enter: "run what is on the line".
      onSendKeys('\r');
    } else {
      onSendText(text);
    }
    setValue('');
  };

  return (
    <div
      className="shrink-0 border-t border-white/10 bg-black/50 px-2 pt-1.5 pb-1 backdrop-blur-md"
      data-soft-input=""
    >
      {/* Row one: the input's old place as a trigger, plus the keys reached for
          constantly. The trigger is `w-32`, not full width — row two carries
          seven keys and needs the room — and it gives way to 64 px before
          anything has to wrap. The draft shows through, so a line typed and
          dismissed is still there to reopen. */}
      <div className="flex flex-wrap items-center gap-1.5">
        <button
          type="button"
          onClick={() => setDialogOpen(true)}
          disabled={!enabled}
          aria-haspopup="dialog"
          aria-label={t('softInput.placeholder')}
          title={t('softInput.placeholder')}
          className="flex h-9 w-32 min-w-16 items-center gap-2 rounded-[6px] border border-white/10 bg-black/40 px-2 text-left transition focus-visible:border-sky-400/50 focus-visible:outline-none disabled:opacity-40"
        >
          <SoftInputIcon className="h-3.5 w-3.5 shrink-0 text-white/40" />
          <span
            className={cn(
              'min-w-0 flex-1 truncate text-sm',
              value ? 'text-slate-100' : 'text-white/35',
            )}
          >
            {value || t('softInput.placeholder')}
          </span>
        </button>
        {(['left', 'up', 'down', 'right'] as const).map((dir) => (
          <button
            key={dir}
            type="button"
            disabled={!enabled}
            aria-label={t(`softInput.${dir}`)}
            onClick={() => onSendKeys(cursorSequence(dir, applicationCursorKeys))}
            className={keyBtn}
          >
            {CURSOR_LABEL[dir]}
          </button>
        ))}
        <button
          type="button"
          disabled={!enabled}
          aria-label={t('softInput.tab')}
          onClick={() => onSendKeys(TAB_SEQUENCE)}
          className={keyBtn}
        >
          {t('softInput.tab')}
        </button>
      </div>

      {/* Row two: paging, the wheel and the panel's own controls, right-aligned
          so the collapse sits at the corner as it always has. */}
      <div className="mt-1.5 flex flex-wrap items-center gap-x-0.5 gap-y-1">
        <span className="flex-1" />
        <button
          type="button"
          disabled={!enabled}
          aria-label={t('softInput.pageUp')}
          onClick={() => onSendKeys(PAGE_UP_SEQUENCE)}
          className={keyBtn}
        >
          {t('softInput.pageUp')}
        </button>
        <button
          type="button"
          disabled={!enabled}
          aria-label={t('softInput.pageDown')}
          onClick={() => onSendKeys(PAGE_DOWN_SEQUENCE)}
          className={keyBtn}
        >
          {t('softInput.pageDown')}
        </button>
        {/* A real wheel, not PgUp/PgDn: these go to the application when it asked
            for mouse reporting, and scroll xterm's own viewport when it did not —
            which is what the wheel over the terminal does. */}
        <button
          type="button"
          disabled={!enabled}
          aria-label={t('softInput.scrollUp')}
          title={t('softInput.scrollUp')}
          onClick={() => onScrollWheel('up')}
          className={keyBtn}
        >
          {t('softInput.scrollUp')}
        </button>
        <button
          type="button"
          disabled={!enabled}
          aria-label={t('softInput.scrollDown')}
          title={t('softInput.scrollDown')}
          onClick={() => onScrollWheel('down')}
          className={keyBtn}
        >
          {t('softInput.scrollDown')}
        </button>
        <button
          type="button"
          disabled={!enabled}
          aria-label={t('softInput.esc')}
          onClick={() => onSendKeys('\u001b')}
          className={keyBtn}
        >
          {t('softInput.esc')}
        </button>
        <button
          type="button"
          disabled={!enabled}
          aria-label={t('softInput.enter')}
          onClick={() => onSendKeys('\r')}
          className={keyBtn}
        >
          {t('softInput.enter')}
        </button>
        <button
          type="button"
          aria-label={t('softInput.collapse')}
          onClick={onCollapse}
          className={cn(keyBtn, 'bg-transparent')}
        >
          ⌄
        </button>
      </div>

      <SoftInputDialog
        open={dialogOpen}
        onOpenChange={setDialogOpen}
        value={value}
        onChange={setValue}
        enabled={enabled}
        onSend={send}
      />
    </div>
  );
}

/**
 * The status-bar button that expands the panel.
 *
 * It must not look like the "send a key" trigger next to it, which is a keyboard
 * outline: this one opens a place to *type a line* and step through the arrows, so
 * it is drawn as an I-beam caret with text lines beside it — unmistakably a text
 * field rather than a keypad.
 */
export function SoftInputIcon({ className }: { className?: string }) {
  return (
    <svg
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.9}
      strokeLinecap="round"
      strokeLinejoin="round"
      className={className}
      aria-hidden="true"
    >
      <path d="M8 5v14" />
      <path d="M6 5h4M6 19h4" />
      <path d="M13 9h7M13 15h4" />
    </svg>
  );
}
