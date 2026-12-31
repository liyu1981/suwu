import { useCallback, useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  type LspServerStatus,
  fetchLspServers,
  installLspServer,
  uninstallLspServer,
} from '../../lib/lsp';

/**
 * The Language Servers section of the Code Explorer settings.
 *
 * The servers Suwu can install for the editor, resolved by the server against
 * this machine. They are not tools: they live under ~/.suwu/lib/lsp, never on
 * PATH, and only run while a code tile has LSP switched on
 * (docs/code_explorer_lsp_support_plan.md §4a). Every action is a POST and
 * the page re-reads the server afterwards: the state lives on disk, never in
 * this component.
 */

const section = 'rounded-[6px] border border-white/10 bg-black/20 p-3';
const sectionLabel = 'text-xs font-medium text-muted-foreground';
const sectionHint = 'mt-2 text-[11px] leading-relaxed text-muted-foreground';
const rowBorder = 'border-t border-white/5 first:border-t-0';

const primaryBtn =
  'shrink-0 rounded border border-sky-500/40 bg-sky-500/15 px-2 py-1 text-xs text-sky-200 ' +
  'outline-none transition-colors hover:bg-sky-500/25 focus-visible:ring-1 focus-visible:ring-sky-400/60 ' +
  'disabled:cursor-not-allowed disabled:opacity-40';

const dangerBtn =
  'shrink-0 rounded border border-red-500/30 bg-red-500/10 px-2 py-1 text-xs text-red-300 ' +
  'outline-none transition-colors hover:bg-red-500/20 focus-visible:ring-1 focus-visible:ring-red-400/60 ' +
  'disabled:cursor-not-allowed disabled:opacity-40';

const badge = 'rounded px-1.5 py-0.5 text-[11px] font-medium';

/** i18n key per toolchain resolution source ("missing" reuses requiresMissing). */
const TOOL_SOURCE_KEYS: Record<string, string> = {
  path: 'lsp.toolSource.path',
  detected: 'lsp.toolSource.detected',
};

export function LspServersSection() {
  const { t } = useTranslation();
  const [servers, setServers] = useState<LspServerStatus[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  /** The server name currently being installed or removed. */
  const [busy, setBusy] = useState<string | null>(null);

  const load = useCallback(async () => {
    try {
      const data = await fetchLspServers();
      setServers(data.servers);
      setError(null);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  useEffect(() => {
    if (!notice) return;
    const id = setTimeout(() => setNotice(null), 4000);
    return () => clearTimeout(id);
  }, [notice]);

  const act = async (server: LspServerStatus, install: boolean) => {
    setBusy(server.name);
    setNotice(null);
    try {
      if (install) {
        const res = await installLspServer(server.name);
        setNotice(
          t(res.skipped ? 'lsp.alreadyInstalled' : 'lsp.installed', {
            name: server.label,
            version: server.version,
          }),
        );
      } else {
        await uninstallLspServer(server.name);
        setNotice(t('lsp.removed', { name: server.label }));
      }
      await load();
    } catch (err) {
      setNotice(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(null);
    }
  };

  return (
    <div className={section}>
      <div className={sectionLabel}>{t('lsp.title')}</div>
      <p className={sectionHint}>{t('lsp.hint')}</p>
      {error && (
        <p className="mt-2 text-[11px] text-red-300" role="alert">
          {error}
        </p>
      )}
      {notice && (
        <p className="mt-2 text-[11px] text-sky-300" role="status">
          {notice}
        </p>
      )}
      <div className="mt-3">
        {(servers ?? []).map((server) => (
          <ServerRow
            key={server.name}
            server={server}
            busy={busy === server.name}
            onInstall={() => void act(server, true)}
            onUninstall={() => void act(server, false)}
          />
        ))}
        {servers === null && !error && (
          <p className="mt-2 text-[11px] text-muted-foreground">{t('lsp.loading')}</p>
        )}
      </div>
    </div>
  );
}

function ServerRow({
  server,
  busy,
  onInstall,
  onUninstall,
}: {
  server: LspServerStatus;
  busy: boolean;
  onInstall: () => void;
  onUninstall: () => void;
}) {
  const { t } = useTranslation();
  const installed = server.state === 'installed';
  const disabled = busy || !server.available;
  return (
    <div className={`${rowBorder} flex items-start gap-3 py-2`}>
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-center gap-2">
          <a
            href={server.homepage}
            target="_blank"
            rel="noreferrer"
            className="truncate text-xs font-medium text-popover-foreground underline-offset-2 hover:underline"
          >
            {server.label}
          </a>
          <span className="text-[11px] text-muted-foreground">{server.version}</span>
          <StateBadge server={server} />
        </div>
        <p className="mt-0.5 text-[11px] leading-relaxed text-muted-foreground">{server.summary}</p>
        <p className="mt-0.5 text-[11px] text-muted-foreground">
          {t('lsp.languages', { list: server.languages.join(', ') })}
          {server.requires && server.requires.length > 0 && (
            <>
              {' · '}
              {t('lsp.requires', { list: server.requires.join(', ') })}
              {/* Bare suffix fallback for a server that reported no resolved
                  tools (e.g. an older daemon). */}
              {(!server.tools || server.tools.length === 0) && !server.requiresMet && (
                <span className="text-amber-300"> ({t('lsp.requiresMissing')})</span>
              )}
            </>
          )}
        </p>
        {server.tools && server.tools.length > 0 && (
          <p className="mt-0.5 flex flex-wrap gap-x-3 gap-y-0.5 text-[11px]">
            {server.tools.map((tool) => {
              const missing = tool.source === 'missing';
              return (
                <span
                  key={tool.key}
                  className={missing ? 'text-amber-300' : 'text-emerald-300'}
                  title={tool.path || undefined}
                >
                  {missing ? '✗' : '✓'} <span className="font-mono">{tool.key}</span>
                  {missing
                    ? ` ${t('lsp.requiresMissing')}`
                    : ` ${tool.path} (${t(TOOL_SOURCE_KEYS[tool.source])})`}
                </span>
              );
            })}
          </p>
        )}
        {server.notes && (
          <p className="mt-0.5 text-[11px] leading-relaxed text-muted-foreground">{server.notes}</p>
        )}
      </div>
      <div className="flex shrink-0 items-center gap-2">
        {installed ? (
          <button
            type="button"
            className={dangerBtn}
            onClick={onUninstall}
            disabled={busy}
            title={t('lsp.removeHint')}
          >
            {busy ? t('lsp.working') : t('lsp.remove')}
          </button>
        ) : (
          <button
            type="button"
            className={primaryBtn}
            onClick={onInstall}
            disabled={disabled}
            title={server.available ? undefined : t('lsp.unsupportedHint')}
          >
            {busy
              ? t('lsp.working')
              : server.state === 'update'
                ? t('lsp.update')
                : t('lsp.install')}
          </button>
        )}
      </div>
    </div>
  );
}

function StateBadge({ server }: { server: LspServerStatus }) {
  const { t } = useTranslation();
  const style: Record<LspServerStatus['state'], string> = {
    installed: 'bg-emerald-500/15 text-emerald-300',
    update: 'bg-sky-500/15 text-sky-300',
    missing: 'bg-white/5 text-muted-foreground',
    unsupported: 'bg-white/5 text-muted-foreground',
    unmanaged: 'bg-amber-500/15 text-amber-300',
  };
  return (
    <span className={`${badge} ${style[server.state]}`}>{t(`lsp.state.${server.state}`)}</span>
  );
}
