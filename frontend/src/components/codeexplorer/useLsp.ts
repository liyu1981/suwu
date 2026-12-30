/**
 * LSP session lifecycle for the Code Explorer tile.
 *
 * One language server process per tile, bound to the active tab's language:
 * switching the active tab to a language the session does not serve restarts
 * it, closing the tile takes it down with the iframe, and the user turns it on
 * and off from the toolbar. The state is never persisted (plan §3): a reload
 * comes back with LSP off.
 */

import { useCallback, useEffect, useRef, useState } from 'react';
import * as monaco from 'monaco-editor';
import { LspClient, type LspServerInfo, type LspState } from '../../lsp/client';
import {
  completionListToMonaco,
  definitionToTargets,
  diagnosticsToMarkers,
  hoverToMonaco,
  uriToString,
} from '../../lsp/convert';
import type { SearchLocation } from './search';
import type { CodeTab } from './useCodeExplorer';

/**
 * Languages the embedded catalog serves (lsp/catalog.json). Kept as a constant
 * so the toggle can refuse fast without a round trip; the catalog is the
 * source of truth for what actually installs.
 */
const SUPPORTED_LANGUAGES = new Set(['rust', 'python', 'typescript', 'javascript', 'go', 'zig']);

const MARKER_OWNER = 'suwu-lsp';
const CHANGE_DEBOUNCE_MS = 150;

export interface LspStatus {
  state: LspState;
  server?: string;
  version?: string;
  error?: string;
}

export interface LspSession {
  status: LspStatus;
  enabled: boolean;
  toggle: () => void;
  restart: () => void;
  /** Call after a successful save so the server re-reads the file. */
  didSave: (path: string) => void;
}

export interface UseLspOptions {
  /** Tile pane id from the iframe URL; the server keys sessions by it. */
  paneId: string | null;
  /** The tile's default directory (`suwu code <dir>`), if any. */
  tileDefaultDir: string | null;
  tabs: CodeTab[];
  activeId: string | null;
  /** Open a definition target: file plus the range to jump to. */
  onNavigate: (path: string, location: SearchLocation) => void;
}

export function useLspSession(options: UseLspOptions): LspSession {
  const { paneId, tileDefaultDir, tabs, activeId, onNavigate } = options;

  const [enabled, setEnabled] = useState(false);
  const [status, setStatus] = useState<LspStatus>({ state: 'off' });
  const [restartNonce, setRestartNonce] = useState(0);

  const clientRef = useRef<LspClient | null>(null);
  const providerDisposables = useRef<monaco.IDisposable[]>([]);
  /** uri -> { version, listener, timer } for documents this session synced. */
  const docsRef = useRef(
    new Map<string, { version: number; listener: monaco.IDisposable | null; timer: number }>(),
  );

  const tabsRef = useRef(tabs);
  tabsRef.current = tabs;
  const activeRef = useRef(activeId);
  activeRef.current = activeId;
  const navigateRef = useRef(onNavigate);
  navigateRef.current = onNavigate;

  const activeTab = tabs.find((tab) => tab.id === activeId) ?? null;
  const language = activeTab?.language ?? null;

  const clearMarkers = useCallback((model: monaco.editor.ITextModel | null) => {
    if (model && !model.isDisposed()) {
      monaco.editor.setModelMarkers(model, MARKER_OWNER, []);
    }
  }, []);

  const teardown = useCallback(() => {
    const client = clientRef.current;
    clientRef.current = null;
    for (const disposables of [providerDisposables.current]) {
      for (const disposable of disposables) disposable.dispose();
    }
    providerDisposables.current = [];
    for (const doc of docsRef.current.values()) {
      doc.listener?.dispose();
      window.clearTimeout(doc.timer);
    }
    docsRef.current.clear();
    for (const tab of tabsRef.current) clearMarkers(tab.model);
    client?.stop();
    setStatus({ state: 'off' });
  }, [clearMarkers]);

  // The session effect: starts when toggled on, restarts when the active
  // language changes, tears down when toggled off or unmounted.
  useEffect(() => {
    if (!enabled) {
      teardown();
      return;
    }
    if (!paneId) {
      setStatus({ state: 'error', error: 'no pane id' });
      return;
    }
    const tab = tabsRef.current.find((candidate) => candidate.id === activeRef.current) ?? null;
    if (!tab) {
      setStatus({ state: 'error', error: 'noFile' });
      return;
    }
    const lang = tab.language;
    if (!SUPPORTED_LANGUAGES.has(lang)) {
      setStatus({ state: 'error', error: 'noLanguage' });
      return;
    }
    const root =
      tileDefaultDir ?? commonBaseDir(tabsRef.current.map((candidate) => candidate.path));
    if (!root) {
      setStatus({ state: 'error', error: 'noRoot' });
      return;
    }

    let cancelled = false;
    const client = new LspClient({
      pane: paneId,
      lang,
      root,
      onState: (state: LspState, info?: LspServerInfo, error?: string) => {
        if (cancelled) return;
        setStatus({
          state,
          server: info?.name,
          version: info?.version,
          error: state === 'error' ? error : undefined,
        });
      },
      onDiagnostics: (uri, diagnostics) => {
        const model = findModel(tabsRef.current, uri);
        if (!model) return;
        monaco.editor.setModelMarkers(model, MARKER_OWNER, diagnosticsToMarkers(diagnostics));
      },
      onLog: (message) => {
        console.debug('[suwu lsp]', message);
      },
    });
    clientRef.current = client;

    // Feature providers, registered for the session's language only.
    const selector: monaco.languages.LanguageSelector = { scheme: 'file', language: lang };
    providerDisposables.current = [
      monaco.languages.registerHoverProvider(selector, {
        provideHover: async (model, position) => {
          if (clientRef.current !== client) return null;
          try {
            const hover = await client.hover(
              uriToString(model.uri),
              position.lineNumber - 1,
              position.column - 1,
            );
            return hoverToMonaco(hover);
          } catch {
            return null;
          }
        },
      }),
      monaco.languages.registerCompletionItemProvider(selector, {
        provideCompletionItems: async (model, position) => {
          if (clientRef.current !== client) return { suggestions: [] };
          try {
            const items = await client.completion(
              uriToString(model.uri),
              position.lineNumber - 1,
              position.column - 1,
            );
            return completionListToMonaco(items);
          } catch {
            return { suggestions: [] };
          }
        },
      }),
      monaco.languages.registerDefinitionProvider(selector, {
        provideDefinition: async (model, position) => {
          if (clientRef.current !== client) return [];
          try {
            const targets = definitionToTargets(
              await client.definition(
                uriToString(model.uri),
                position.lineNumber - 1,
                position.column - 1,
              ),
            );
            if (targets.length === 0) return [];
            const currentUri = uriToString(model.uri);
            const first = targets[0];
            const targetUri = 'file://' + first.path.split('/').map(encodeURIComponent).join('/');
            if (targetUri !== currentUri) {
              // Cross-file definitions go through the app's open flow: the
              // standalone editor cannot open files on its own.
              navigateRef.current(first.path, {
                line: first.range.startLineNumber,
                column: first.range.startColumn,
                endLine: first.range.endLineNumber,
                endColumn: first.range.endColumn,
              });
              return [];
            }
            return targets.map((target) => ({
              uri: model.uri,
              range: target.range,
            }));
          } catch {
            return [];
          }
        },
      }),
    ];

    client.start().catch((error: unknown) => {
      if (cancelled) return;
      setStatus({
        state: 'error',
        error: error instanceof Error ? error.message : String(error),
      });
    });

    return () => {
      cancelled = true;
      teardown();
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [enabled, language, restartNonce, paneId, tileDefaultDir]);

  // Document synchronization: open what the session has not seen, close what
  // the tabs dropped, and forward edits (debounced, full text).
  useEffect(() => {
    const client = clientRef.current;
    if (!client || status.state !== 'ready') return;

    const liveUris = new Set<string>();
    for (const tab of tabs) {
      const uri = uriToString(tab.model.uri);
      liveUris.add(uri);
      const existing = docsRef.current.get(uri);
      if (existing) continue;
      const doc = { version: 1, listener: null as monaco.IDisposable | null, timer: 0 };
      doc.listener = tab.model.onDidChangeContent(() => {
        window.clearTimeout(doc.timer);
        doc.timer = window.setTimeout(() => {
          if (clientRef.current !== client || tab.model.isDisposed()) return;
          doc.version += 1;
          client.didChange(uri, doc.version, tab.model.getValue());
        }, CHANGE_DEBOUNCE_MS);
      });
      docsRef.current.set(uri, doc);
      client.didOpen(uri, tab.language, doc.version, tab.model.getValue());
    }
    for (const [uri, doc] of docsRef.current) {
      if (liveUris.has(uri)) continue;
      doc.listener?.dispose();
      window.clearTimeout(doc.timer);
      docsRef.current.delete(uri);
      client.didClose(uri);
      const model = monaco.editor.getModel(monaco.Uri.parse(uri));
      clearMarkers(model);
    }
  }, [tabs, status.state, clearMarkers]);

  // Report status to the tile toolbar (outside the iframe).
  useEffect(() => {
    if (window.parent === window) return;
    window.parent.postMessage({ type: 'code-lsp-status', status }, '*');
  }, [status]);

  // While LSP serves TypeScript/JavaScript, switch the editor's built-in TS
  // service off so squiggles are not doubled (plan §6). Restored on teardown.
  // The types mark the legacy defaults deprecated, but the runtime object is
  // what plain monaco-editor still ships.
  useEffect(() => {
    if (status.state !== 'ready') return;
    if (language !== 'typescript' && language !== 'javascript') return;
    const ts = monaco.languages.typescript as unknown as {
      typescriptDefaults: { setDiagnosticsOptions(o: Record<string, boolean>): void };
      javascriptDefaults: { setDiagnosticsOptions(o: Record<string, boolean>): void };
    };
    const defaults = language === 'typescript' ? ts.typescriptDefaults : ts.javascriptDefaults;
    defaults.setDiagnosticsOptions({ noSemanticValidation: true, noSyntaxValidation: true });
    return () => {
      defaults.setDiagnosticsOptions({ noSemanticValidation: false, noSyntaxValidation: false });
    };
  }, [status.state, language]);

  const toggle = useCallback(() => setEnabled((value) => !value), []);
  const restart = useCallback(() => setRestartNonce((value) => value + 1), []);
  const didSave = useCallback((path: string) => {
    const client = clientRef.current;
    if (!client) return;
    for (const tab of tabsRef.current) {
      if (tab.path === path) {
        client.didSave(uriToString(tab.model.uri));
        return;
      }
    }
  }, []);

  return { status, enabled, toggle, restart, didSave };
}

function findModel(tabs: CodeTab[], uri: string): monaco.editor.ITextModel | null {
  for (const tab of tabs) {
    if (uriToString(tab.model.uri) === uri && !tab.model.isDisposed()) return tab.model;
  }
  return null;
}

/** Longest common directory prefix of the open files, or null. */
function commonBaseDir(paths: string[]): string | null {
  if (paths.length === 0) return null;
  let base = paths[0];
  for (const path of paths.slice(1)) {
    while (!path.startsWith(base + '/')) {
      const idx = base.lastIndexOf('/');
      if (idx <= 0) return null;
      base = base.slice(0, idx);
    }
  }
  return base.includes('/') ? base : null;
}
