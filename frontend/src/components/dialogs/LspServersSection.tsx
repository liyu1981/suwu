import { useCallback, useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  type LspServerStatus,
  fetchLspServers,
  fetchLspToolpaths,
  installLspServer,
  saveLspToolpaths,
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
  user: 'lsp.toolSource.user',
  env: 'lsp.toolSource.env',
  path: 'lsp.toolSource.path',
  detected: 'lsp.toolSource.detected',
};

const toolBtn =
  'rounded border border-white/10 px-1 py-px text-[10px] text-muted-foreground ' +
  'outline-none transition-colors hover:border-white/25 hover:text-foreground ' +
  'disabled:cursor-not-allowed disabled:opacity-40';

export function LspServersSection() {
  const { t } = useTranslation();
  const [servers, setServers] = useState<LspServerStatus[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  /** The server name currently being installed or removed. */
  const [busy, setBusy] = useState<string | null>(null);
  /** User toolchain overrides, server-side (docs/lsp_toolchain_resolution_plan.md). */
  const [toolpaths, setToolpaths] = useState<Record<string, string>>({});
  const [toolBusy, setToolBusy] = useState(false);
  const [toolError, setToolError] = useState<string | null>(null);

  const load = useCallback(async () => {
    try {
      const data = await fetchLspServers();
      setServers(data.servers);
      setError(null);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
      return;
    }
    try {
      setToolpaths(await fetchLspToolpaths());
    } catch {
      // An older daemon without the route: overrides stay empty, and saving
      // will surface the error then.
      setToolpaths({});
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

  /** Pin one toolchain binary; resolves true when the store accepted it. */
  const saveToolpath = async (key: string, value: string): Promise<boolean> => {
    setToolBusy(true);
    setToolError(null);
    try {
      const saved = await saveLspToolpaths({ ...toolpaths, [key]: value });
      setToolpaths(saved);
      await load();
      return true;
    } catch (err) {
      setToolError(err instanceof Error ? err.message : String(err));
      return false;
    } finally {
      setToolBusy(false);
    }
  };

  /** Drop one override and fall back to auto-detection. */
  const resetToolpath = async (key: string): Promise<void> => {
    setToolBusy(true);
    setToolError(null);
    try {
      const next = { ...toolpaths };
      delete next[key];
      setToolpaths(await saveLspToolpaths(next));
      await load();
    } catch (err) {
      setToolError(err instanceof Error ? err.message : String(err));
    } finally {
      setToolBusy(false);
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
      {toolError && (
        <p className="mt-2 text-[11px] text-red-300" role="alert">
          {toolError}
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
            toolBusy={toolBusy}
            onInstall={() => void act(server, true)}
            onUninstall={() => void act(server, false)}
            onSaveToolpath={saveToolpath}
            onResetToolpath={(key) => void resetToolpath(key)}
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
  toolBusy,
  onInstall,
  onUninstall,
  onSaveToolpath,
  onResetToolpath,
}: {
  server: LspServerStatus;
  busy: boolean;
  toolBusy: boolean;
  onInstall: () => void;
  onUninstall: () => void;
  /** Pin one toolchain binary; resolves true when the store accepted it. */
  onSaveToolpath: (key: string, value: string) => Promise<boolean>;
  onResetToolpath: (key: string) => void;
}) {
  const { t } = useTranslation();
  const installed = server.state === 'installed';
  const disabled = busy || !server.available;
  /** The tool whose path is being edited inline, if any. */
  const [editingTool, setEditingTool] = useState<string | null>(null);
  const [editValue, setEditValue] = useState('');

  const submitToolpath = async (key: string) => {
    const value = editValue.trim();
    if (!value) return;
    if (await onSaveToolpath(key, value)) setEditingTool(null);
  };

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
          <div className="mt-0.5 flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px]">
            {server.tools.map((tool) => {
              const missing = tool.source === 'missing';
              if (editingTool === tool.key) {
                return (
                  <span key={tool.key} className="flex items-center gap-1">
                    <input
                      type="text"
                      value={editValue}
                      onChange={(event) => setEditValue(event.target.value)}
                      onKeyDown={(event) => {
                        if (event.key === 'Enter') void submitToolpath(tool.key);
                        if (event.key === 'Escape') setEditingTool(null);
                      }}
                      placeholder={t('lsp.toolPathPlaceholder', { tool: tool.key })}
                      disabled={toolBusy}
                      autoFocus
                      className="w-64 rounded border border-white/15 bg-black/30 px-1.5 py-0.5 font-mono text-[11px] text-popover-foreground outline-none focus:border-sky-400/50 disabled:opacity-40"
                    />
                    <button
                      type="button"
                      className={toolBtn}
                      disabled={toolBusy}
                      onClick={() => void submitToolpath(tool.key)}
                    >
                      {toolBusy ? '…' : t('lsp.toolSave')}
                    </button>
                    <button
                      type="button"
                      className={toolBtn}
                      disabled={toolBusy}
                      onClick={() => setEditingTool(null)}
                    >
                      {t('app.cancel')}
                    </button>
                  </span>
                );
              }
              return (
                <span key={tool.key} className="flex items-center gap-1">
                  <span
                    className={missing ? 'text-amber-300' : 'text-emerald-300'}
                    title={tool.path || undefined}
                  >
                    {missing ? '✗' : '✓'} <span className="font-mono">{tool.key}</span>
                    {missing
                      ? ` ${t('lsp.requiresMissing')}`
                      : ` ${tool.path} (${t(TOOL_SOURCE_KEYS[tool.source])})`}
                  </span>
                  {tool.source === 'user' ? (
                    <button
                      type="button"
                      className={toolBtn}
                      disabled={toolBusy}
                      onClick={() => onResetToolpath(tool.key)}
                      title={t('lsp.toolResetHint')}
                    >
                      {t('lsp.toolReset')}
                    </button>
                  ) : (
                    <button
                      type="button"
                      className={toolBtn}
                      disabled={toolBusy}
                      onClick={() => {
                        setEditingTool(tool.key);
                        setEditValue(tool.path);
                      }}
                    >
                      {t('lsp.toolSet')}
                    </button>
                  )}
                </span>
              );
            })}
          </div>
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
