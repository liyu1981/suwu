import { useTranslation } from 'react-i18next';
import { SearchIcon } from '../icons';
import type { CodeTab } from './useCodeExplorer';
import type { LspSession } from './useLsp';

interface TabBarProps {
  tabs: CodeTab[];
  activeId: string | null;
  dirty: Record<string, boolean>;
  onSelect: (id: string) => void;
  onClose: (id: string) => void;
  onOpen: () => void;
  onSearch: () => void;
  treeOpen: boolean;
  onToggleTree: () => void;
  lsp: LspSession;
}

const iconBtn =
  'grid h-6 w-6 shrink-0 place-items-center rounded text-white/50 transition hover:bg-white/10 hover:text-white disabled:cursor-not-allowed disabled:opacity-30 disabled:hover:bg-transparent';

/** Tab strip with the search, new-file and language-server buttons on the left. */
export function TabBar({
  tabs,
  activeId,
  dirty,
  onSelect,
  onClose,
  onOpen,
  onSearch,
  treeOpen,
  onToggleTree,
  lsp,
}: TabBarProps) {
  const { t } = useTranslation();

  // The language-server toggle mirrors the old tile-toolbar button: the
  // status chip in the editor's status bar carries the detail.
  const lspOn = lsp.status.state !== 'off';
  const lspTitle = lspOn
    ? lsp.status.state === 'error'
      ? `${lsp.status.error ?? t('codeExplorer.lsp.error')} — ${t('codeExplorer.lsp.off')}`
      : `${lsp.status.server ?? 'LSP'} — ${t('codeExplorer.lsp.off')}`
    : t('codeExplorer.lsp.button');
  const lspTone = !lspOn
    ? 'text-white/50 hover:text-white'
    : lsp.status.state === 'error'
      ? 'text-red-400 hover:text-red-300'
      : lsp.status.state === 'starting'
        ? 'animate-pulse text-sky-300'
        : 'text-emerald-300 hover:text-emerald-200';

  return (
    <div className="flex h-9 shrink-0 items-center gap-1 border-b border-white/5 bg-black/20 pr-1">
      <button
        type="button"
        onClick={onToggleTree}
        aria-pressed={treeOpen}
        aria-label={t('codeExplorer.tree')}
        title={t('codeExplorer.tree')}
        className={`${iconBtn} ml-1`}
      >
        {/* A panel with a left column: the tree's home. */}
        <svg
          className="h-3.5 w-3.5"
          viewBox="0 0 16 16"
          fill="none"
          stroke="currentColor"
          strokeWidth="1.5"
          strokeLinecap="round"
          strokeLinejoin="round"
        >
          <rect x="1.75" y="2.75" width="12.5" height="10.5" rx="1.5" />
          <path d="M6 2.75v10.5" />
          <path d="M3.5 5.5h1M3.5 8h1M3.5 10.5h1" />
        </svg>
      </button>
      <button
        type="button"
        onClick={onSearch}
        aria-label={t('codeExplorer.search.open')}
        title={t('codeExplorer.search.open')}
        className={`${iconBtn} ml-1`}
      >
        <SearchIcon className="h-3.5 w-3.5" />
      </button>
      <button
        type="button"
        onClick={lsp.toggle}
        aria-label={t('codeExplorer.lsp.button')}
        aria-pressed={lspOn}
        title={lspTitle}
        className={`grid h-6 w-6 shrink-0 place-items-center rounded transition ${lspTone}`}
      >
        {/* Angle brackets with a slash: the language-server glyph. */}
        <svg
          className="h-3.5 w-3.5"
          viewBox="0 0 16 16"
          fill="none"
          stroke="currentColor"
          strokeWidth="1.5"
          strokeLinecap="round"
          strokeLinejoin="round"
        >
          <path d="M5.5 4 2 8l3.5 4" />
          <path d="M10.5 4 14 8l-3.5 4" />
          <path d="M9 3.5 7 12.5" />
        </svg>
      </button>
      <button
        type="button"
        onClick={onOpen}
        aria-label={t('codeExplorer.openFile')}
        title={t('codeExplorer.openFile')}
        className={iconBtn}
      >
        <svg
          className="h-3.5 w-3.5"
          viewBox="0 0 16 16"
          fill="none"
          stroke="currentColor"
          strokeWidth="1.5"
          strokeLinecap="round"
        >
          <path d="M8 3.5v9M3.5 8h9" />
        </svg>
      </button>

      <div className="flex min-w-0 flex-1 items-center gap-0.5 overflow-x-auto px-1 scrollbar-thin">
        {tabs.map((tab) => {
          const name = tab.path.split('/').pop() ?? tab.path;
          const isActive = tab.id === activeId;
          const isDirty = dirty[tab.id];
          return (
            <div
              key={tab.id}
              className={`group flex h-7 shrink-0 items-center gap-1.5 rounded px-2 text-xs tracking-[-0.01em] transition ${
                isActive
                  ? 'bg-white/10 text-white'
                  : 'text-white/50 hover:bg-white/5 hover:text-white/80'
              }`}
              title={tab.path}
            >
              <button
                type="button"
                onClick={() => onSelect(tab.id)}
                className="max-w-[12rem] truncate"
              >
                {name}
              </button>
              {isDirty && (
                <span
                  className="h-1.5 w-1.5 shrink-0 rounded-full bg-amber-400"
                  aria-label={t('codeExplorer.unsaved')}
                />
              )}
              <button
                type="button"
                onClick={() => onClose(tab.id)}
                aria-label={t('codeExplorer.closeTab')}
                className="grid h-4 w-4 shrink-0 place-items-center rounded text-white/40 opacity-0 transition group-hover:opacity-100 hover:bg-white/10 hover:text-white"
              >
                <svg
                  className="h-2.5 w-2.5"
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
          );
        })}
      </div>
    </div>
  );
}
