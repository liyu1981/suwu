import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { cn } from '@/lib/utils';
import { FileIcon, FolderIcon } from '../icons';
import { authFetch } from '../../lib/api';
import { hostedByMobileShell, isTouchFirst } from '../../lib/mobile';
import { joinPath, parentPath } from '../../lib/paths';
import type { OpenPathResult } from './useCodeExplorer';

interface DirEntry {
  name: string;
  isDir: boolean;
}

export interface FileTreeProps {
  /** Where the tree starts: the tile's default directory or home, whichever
   *  the caller has resolved so far (null while home is still loading). */
  rootDir: string | null;
  /** The open tab, so the file you are editing is marked in the tree. */
  activePath?: string | null;
  onOpenFile: (path: string) => Promise<OpenPathResult> | OpenPathResult;
  /** Bumped by the parent to re-read the root after files change on disk. */
  refreshToken?: number;
}

/**
 * The code editor's file tree.
 *
 * Directories load on demand — a root like `/` would otherwise ask for
 * everything — and stay collapsed until opened, so the first thing you see is
 * one line per top-level entry rather than a wall of paths.
 *
 * A file opens on double-click, which is what a tree implies; on a touch
 * device, where a double tap is awkward, a single tap does the same thing (and
 * `openPath` deduplicates, so the two events cannot open two tabs). A file the
 * editor will not open — a binary — is refused by `openPath` and reported here
 * instead of an empty buffer full of mojibake.
 */
export function FileTree({ rootDir, activePath, onOpenFile }: FileTreeProps) {
  const { t } = useTranslation();
  const [children, setChildren] = useState<Record<string, DirEntry[]>>({});
  const [expanded, setExpanded] = useState<ReadonlySet<string>>(() => new Set());
  const [error, setError] = useState<string | null>(null);
  const loadedRef = useRef<Set<string>>(new Set());
  const [refreshTick, setRefreshTick] = useState(0);
  // The root the caller asked for, plus wherever the tree has climbed to since:
  // following `rootDir` when it changes (the tile's default directory arriving
  // late) while letting the user browse upward from it.
  const [root, setRoot] = useState<string | null>(rootDir);
  const touch = hostedByMobileShell() || isTouchFirst();

  const loadDir = useCallback(
    async (dir: string) => {
      if (loadedRef.current.has(dir)) return;
      loadedRef.current.add(dir);
      try {
        const res = await authFetch(`/api/files?path=${encodeURIComponent(dir)}`, {
          cache: 'no-store',
        });
        if (!res.ok) throw new Error(`HTTP ${res.status}`);
        const data = await res.json();
        const list: DirEntry[] = Array.isArray(data?.entries) ? data.entries : [];
        const entries = list
          .filter((entry) => entry.name !== '.')
          .sort((a, b) => (a.isDir === b.isDir ? a.name.localeCompare(b.name) : a.isDir ? -1 : 1));
        setChildren((prev) => ({ ...prev, [dir]: entries }));
        setError(null);
      } catch (err) {
        loadedRef.current.delete(dir);
        setError(err instanceof Error ? err.message : t('codeExplorer.treeLoadFailed'));
      }
    },
    [t],
  );

  useEffect(() => {
    setRoot(rootDir);
  }, [rootDir]);

  // (Re)start from the root: a new root, climbing up, or the header's refresh
  // forgets everything loaded so far.
  useEffect(() => {
    loadedRef.current = new Set();
    setChildren({});
    setExpanded(new Set());
    setError(null);
    if (root) void loadDir(root);
  }, [root, refreshTick, loadDir]);

  const toggle = useCallback(
    (dir: string) => {
      setExpanded((prev) => {
        const next = new Set(prev);
        if (next.has(dir)) next.delete(dir);
        else next.add(dir);
        return next;
      });
      void loadDir(dir);
    },
    [loadDir],
  );

  const open = useCallback(
    (path: string) => {
      // The result is the caller's business: it owns the toast for a refused
      // binary and the tab focus for a successful open.
      void Promise.resolve(onOpenFile(path));
    },
    [onOpenFile],
  );

  const rows = (dir: string, depth: number): ReactNode => {
    const entries = children[dir];
    if (!entries) return null;
    return entries.map((entry) => {
      const path = joinPath(dir, entry.name);
      if (entry.isDir) {
        const isOpen = expanded.has(path);
        return (
          <div key={path}>
            <button
              type="button"
              onClick={() => toggle(path)}
              aria-expanded={isOpen}
              aria-label={entry.name}
              className="flex w-full items-center gap-1.5 rounded-[4px] px-1.5 py-1 text-left text-sm text-white/70 transition hover:bg-white/[0.06] hover:text-white"
              style={{ paddingLeft: 4 + depth * 12 }}
            >
              <span className="w-2 shrink-0 text-[10px] text-white/40">{isOpen ? '▾' : '▸'}</span>
              <FolderIcon
                className={cn(
                  'h-3.5 w-3.5 shrink-0',
                  isOpen ? 'text-yellow-400/90' : 'text-yellow-400/60',
                )}
              />
              <span className="min-w-0 flex-1 truncate">{entry.name}</span>
            </button>
            {isOpen && rows(path, depth + 1)}
          </div>
        );
      }
      const isActive = activePath === path;
      return (
        <button
          key={path}
          type="button"
          onClick={touch ? () => open(path) : undefined}
          onDoubleClick={() => open(path)}
          title={`${entry.name} — ${t('codeExplorer.openFileHint')}`}
          className={cn(
            'flex w-full items-center gap-1.5 rounded-[4px] px-1.5 py-1 text-left text-sm transition',
            isActive
              ? 'bg-white/10 text-white'
              : 'text-white/60 hover:bg-white/[0.06] hover:text-white',
          )}
          style={{ paddingLeft: 4 + depth * 12 }}
        >
          <span className="w-2 shrink-0" />
          <FileIcon
            className={cn('h-3.5 w-3.5 shrink-0', isActive ? 'text-sky-300' : 'text-white/40')}
          />
          <span className="min-w-0 flex-1 truncate">{entry.name}</span>
        </button>
      );
    });
  };

  return (
    <div className="flex min-h-0 w-56 shrink-0 flex-col border-r border-white/5 bg-black/20">
      <div className="flex h-7 shrink-0 items-center gap-1.5 border-b border-white/5 px-2">
        <button
          type="button"
          onClick={() => {
            if (!root) return;
            const parent = parentPath(root);
            if (parent !== root) setRoot(parent);
          }}
          disabled={!root || parentPath(root) === root}
          aria-label={t('codeExplorer.up')}
          title={t('codeExplorer.up')}
          className="grid h-5 w-5 shrink-0 place-items-center rounded text-white/40 transition hover:bg-white/10 hover:text-white disabled:cursor-not-allowed disabled:opacity-25 disabled:hover:bg-transparent"
        >
          <svg className="h-3 w-3" viewBox="0 0 16 16" fill="currentColor">
            <path d="M7.78 3.72a.75.75 0 0 1 1.06 0l3.75 3.75a.75.75 0 0 1-1.06 1.06L9 5.56v7.69a.75.75 0 0 1-1.5 0V5.56L5.03 8.53a.75.75 0 0 1-1.06-1.06l3.81-3.75z" />
          </svg>
        </button>
        <span className="min-w-0 flex-1 truncate text-[10px] uppercase tracking-wider text-white/40">
          {root || t('codeExplorer.tree')}
        </span>
        <button
          type="button"
          onClick={() => setRefreshTick((value) => value + 1)}
          aria-label={t('codeExplorer.refresh')}
          title={t('codeExplorer.refresh')}
          className="grid h-5 w-5 shrink-0 place-items-center rounded text-white/40 transition hover:bg-white/10 hover:text-white"
        >
          <svg
            className="h-3 w-3"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            strokeWidth="2"
            strokeLinecap="round"
            strokeLinejoin="round"
          >
            <path d="M21 12a9 9 0 0 0-9-9 9.75 9.75 0 0 0-6.74 2.74L3 8" />
            <path d="M3 3v5h5" />
            <path d="M3 12a9 9 0 0 0 9 9 9.75 9.75 0 0 0 6.74-2.74L21 16" />
            <path d="M16 16h5v5" />
          </svg>
        </button>
      </div>

      <div className="min-h-0 flex-1 overflow-y-auto scrollbar-thin px-1 py-1">
        {error ? (
          <div className="px-2 py-3 text-[11px] text-red-300">{error}</div>
        ) : !root ? (
          <div className="px-2 py-3 text-[11px] text-white/40">{t('codeExplorer.noFiles')}</div>
        ) : children[root]?.length === 0 ? (
          <div className="px-2 py-3 text-[11px] text-white/40">{t('codeExplorer.emptyFolder')}</div>
        ) : (
          rows(root, 0)
        )}
      </div>
    </div>
  );
}
