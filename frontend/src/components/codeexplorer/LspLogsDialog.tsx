import { useEffect, useRef } from 'react';
import { useTranslation } from 'react-i18next';
import { LSP_ERROR_KEYS, type LspSession } from './useLsp';

interface LspLogsDialogProps {
  lsp: LspSession;
  onClose: () => void;
}

function formatTime(time: number): string {
  const d = new Date(time);
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
}

/**
 * The tile's language server at a glance: status, the session log (lifecycle
 * transitions, bridge announcements, server window/logMessage output) and a
 * restart control. Opened from the status-bar chip.
 */
export function LspLogsDialog({ lsp, onClose }: LspLogsDialogProps) {
  const { t } = useTranslation();
  const listRef = useRef<HTMLDivElement>(null);

  // Keep the newest line in view as the session logs.
  useEffect(() => {
    const el = listRef.current;
    if (el) el.scrollTop = el.scrollHeight;
  }, [lsp.logs]);

  const status = lsp.status;
  const errorText = status.error
    ? LSP_ERROR_KEYS[status.error]
      ? t(LSP_ERROR_KEYS[status.error])
      : status.error
    : null;
  const dot =
    status.state === 'ready'
      ? 'bg-emerald-400'
      : status.state === 'starting'
        ? 'animate-pulse bg-sky-400'
        : 'bg-red-400';

  return (
    <div
      className="absolute inset-0 z-20 flex items-center justify-center bg-black/50"
      onClick={onClose}
    >
      <div
        className="glass-control menu-glass flex h-[70%] w-[min(92%,36rem)] flex-col gap-2 rounded-lg p-3"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex items-center justify-between gap-2">
          <span className="flex min-w-0 items-center gap-2 text-base tracking-tight">
            <span className={`h-2 w-2 shrink-0 rounded-full ${dot}`} />
            <span className="truncate">
              {t('codeExplorer.lsp.dialogTitle')}
              {status.server ? ` — ${status.server}` : ''}
              {status.version ? ` v${status.version}` : ''}
            </span>
          </span>
          <button
            type="button"
            onClick={onClose}
            aria-label={t('codeExplorer.cancel')}
            className="grid h-6 w-6 shrink-0 place-items-center rounded text-white/50 transition hover:bg-white/10 hover:text-white"
          >
            <svg
              className="h-3.5 w-3.5"
              viewBox="0 0 16 16"
              fill="none"
              stroke="currentColor"
              strokeWidth="1.75"
              strokeLinecap="round"
            >
              <path d="M4 4l8 8M12 4l-8 8" />
            </svg>
          </button>
        </div>

        {errorText && (
          <div className="shrink-0 rounded border border-red-500/20 bg-red-500/10 px-2 py-1 text-[11px] text-red-200">
            {errorText}
          </div>
        )}

        <div
          ref={listRef}
          className="min-h-0 flex-1 overflow-y-auto rounded border border-white/5 bg-black/25 p-2 font-mono text-[11px] leading-relaxed text-white/70 scrollbar-thin"
        >
          {lsp.logs.length === 0 ? (
            <div className="text-white/35">{t('codeExplorer.lsp.logsEmpty')}</div>
          ) : (
            lsp.logs.map((entry, index) => (
              <div key={index} className="flex gap-2">
                <span className="shrink-0 text-white/30">{formatTime(entry.time)}</span>
                <span className="min-w-0 break-words">{entry.text}</span>
              </div>
            ))
          )}
        </div>

        <div className="flex shrink-0 items-center justify-end gap-2">
          <button
            type="button"
            onClick={lsp.restart}
            className="glass-btn rounded-md bg-white/10 px-3 py-1 text-xs text-white/85 transition hover:bg-white/15"
          >
            {t('codeExplorer.lsp.restartAction')}
          </button>
          <button
            type="button"
            onClick={onClose}
            className="glass-btn rounded-md px-3 py-1 text-xs text-white/60 transition hover:bg-white/10 hover:text-white/85"
          >
            {t('codeExplorer.cancel')}
          </button>
        </div>
      </div>
    </div>
  );
}
