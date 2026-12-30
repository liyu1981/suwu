/**
 * A small, scoped LSP client for the Code Explorer.
 *
 * The plan (docs/code_explorer_lsp_support_plan.md §6) preferred
 * `monaco-languageclient`, but that library only works with the
 * @codingame/monaco-vscode fork of Monaco (v8+) or pins monaco-editor 0.45
 * (v7); Suwu runs plain monaco-editor 0.56, and `vscode-languageclient` needs
 * a `vscode` module this app does not have. So the protocol layer is
 * hand-rolled and deliberately narrow: the initialize handshake, document
 * synchronization, and the four features v1 exposes (diagnostics, hover,
 * completion, definition). Types come from vscode-languageserver-protocol so
 * the wire shapes stay authoritative.
 *
 * Transport: the suwu bridge (/ws/lsp) carries one JSON-RPC message per
 * WebSocket text frame — no Content-Length framing on the wire — plus
 * control frames (`{"__suwu": ...}`) the bridge uses to announce the server
 * and to report its own shutdown.
 */

import type { CompletionItem, Diagnostic, Hover, Location } from 'vscode-languageserver-protocol';
import { fetchToken } from '../lib/api';

export type LspState = 'off' | 'starting' | 'ready' | 'error';

export interface LspServerInfo {
  name: string;
  version?: string;
}

export interface LspClientOptions {
  /** Tile pane id; the server keys the session by it. */
  pane: string;
  /** Monaco language id of the file being edited. */
  lang: string;
  /** Absolute workspace root the server should index. */
  root: string;
  onState: (state: LspState, info?: LspServerInfo, error?: string) => void;
  onDiagnostics: (uri: string, diagnostics: Diagnostic[]) => void;
  onLog?: (message: string) => void;
}

interface Pending {
  resolve: (value: unknown) => void;
  reject: (error: Error) => void;
}

export class LspClient {
  private ws: WebSocket | null = null;
  private nextId = 1;
  private pending = new Map<number, Pending>();
  private state: LspState = 'off';
  private info: LspServerInfo | null = null;
  private stopped = false;
  private opts: LspClientOptions;

  constructor(opts: LspClientOptions) {
    this.opts = opts;
  }

  getState(): LspState {
    return this.state;
  }

  getServerInfo(): LspServerInfo | null {
    return this.info;
  }

  /** Connect, run the initialize handshake, and report `ready`. */
  async start(): Promise<void> {
    this.stopped = false;
    this.setState('starting');
    const { token } = await fetchToken();
    if (this.stopped) return;
    const params = new URLSearchParams({
      pane: this.opts.pane,
      lang: this.opts.lang,
      root: this.opts.root,
      token,
    });
    const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
    const ws = new WebSocket(`${protocol}//${window.location.host}/ws/lsp?${params}`);
    this.ws = ws;

    ws.onmessage = (event) => this.onFrame(event.data);
    ws.onclose = (event) => {
      if (this.stopped) return;
      const reason = event.reason || `connection closed (code ${event.code})`;
      this.rejectAll(new Error(reason));
      this.setState('error', undefined, reason);
    };
    ws.onerror = () => {
      // onclose always follows; the reason lives there.
    };

    await this.initialize();
  }

  /** Ask the server to shut down and close the socket. Best-effort: the
   * bridge tears the process down on detach even if this goes nowhere. */
  stop(): void {
    this.stopped = true;
    const ws = this.ws;
    this.ws = null;
    if (!ws || ws.readyState === WebSocket.CLOSED) return;
    if (ws.readyState === WebSocket.OPEN) {
      // The LSP shutdown/exit pair; the bridge also handles the disconnect
      // server-side, so a failure here changes nothing.
      void this.sendRequest('shutdown', undefined).catch(() => {});
      void this.sendNotification('exit', undefined).catch(() => {});
    }
    try {
      ws.close(1000, 'client shutdown');
    } catch {
      // Already going away.
    }
    this.setState('off');
  }

  // ---- document synchronization -------------------------------------------

  didOpen(uri: string, languageId: string, version: number, text: string): void {
    void this.sendNotification('textDocument/didOpen', {
      textDocument: { uri, languageId, version, text },
    });
  }

  /** Full-text change: simplest shape every server accepts, and the buffers
   * here are editor-sized, not repo-sized. */
  didChange(uri: string, version: number, text: string): void {
    void this.sendNotification('textDocument/didChange', {
      textDocument: { uri, version },
      contentChanges: [{ text }],
    });
  }

  didSave(uri: string): void {
    void this.sendNotification('textDocument/didSave', { textDocument: { uri } });
  }

  didClose(uri: string): void {
    void this.sendNotification('textDocument/didClose', { textDocument: { uri } });
  }

  // ---- features -------------------------------------------------------------

  hover(uri: string, line: number, character: number): Promise<Hover | null> {
    return this.request<Hover | null>('textDocument/hover', {
      textDocument: { uri },
      position: { line, character },
    });
  }

  completion(uri: string, line: number, character: number): Promise<CompletionItem[] | null> {
    return this.request<CompletionItem[] | null>('textDocument/completion', {
      textDocument: { uri },
      position: { line, character },
    });
  }

  definition(uri: string, line: number, character: number): Promise<Location[] | null> {
    return this.request<Location[] | null>('textDocument/definition', {
      textDocument: { uri },
      position: { line, character },
    });
  }

  // ---- internals ------------------------------------------------------------

  private async initialize(): Promise<void> {
    const rootUri = toFileUri(this.opts.root);
    const result = await this.sendRequest('initialize', {
      processId: null,
      clientInfo: { name: 'suwu-code-explorer', version: '1.0.0' },
      locale: typeof navigator !== 'undefined' ? navigator.language : undefined,
      rootUri,
      workspaceFolders: this.opts.root
        ? [{ uri: rootUri, name: basename(this.opts.root) }]
        : undefined,
      capabilities: {
        textDocument: {
          hover: { contentFormat: ['markdown', 'plaintext'] },
          completion: {
            completionItem: {
              snippetSupport: false,
              documentationFormat: ['markdown', 'plaintext'],
            },
          },
          definition: {},
          publishDiagnostics: { relatedInformation: true },
        },
        workspace: { configuration: true, applyEdit: false, workspaceFolders: true },
        window: { showMessage: {}, showDocument: {} },
        general: { positionEncodings: ['utf-16'] },
      },
    });
    if (this.stopped) return;
    void result;
    await this.sendNotification('initialized', {});
    this.setState('ready');
  }

  private onFrame(raw: string): void {
    let msg: Record<string, unknown>;
    try {
      msg = JSON.parse(raw) as Record<string, unknown>;
    } catch {
      return;
    }
    // Bridge control frames.
    if (msg.__suwu === 'start') {
      this.info = {
        name: String(msg.server ?? ''),
        version: msg.version === undefined ? undefined : String(msg.version),
      };
      this.opts.onState(this.state, this.info);
      return;
    }
    if (msg.__suwu === 'close') {
      const reason = String(msg.reason ?? 'language server stopped');
      this.stopped = true;
      this.rejectAll(new Error(reason));
      this.setState('error', undefined, reason);
      return;
    }

    const id = msg.id as number | string | undefined;
    const method = msg.method as string | undefined;

    if (id !== undefined && method !== undefined) {
      // Server -> client request.
      void this.handleServerRequest(id, method, msg.params);
      return;
    }
    if (id !== undefined) {
      // Response to one of our requests.
      const pending = this.pending.get(id as number);
      if (!pending) return;
      this.pending.delete(id as number);
      if (msg.error !== undefined && msg.error !== null) {
        const err = msg.error as { message?: string };
        pending.reject(new Error(err?.message ?? 'language server error'));
      } else {
        pending.resolve(msg.result);
      }
      return;
    }
    if (method) {
      this.handleNotification(method, msg.params);
    }
  }

  private handleNotification(method: string, params: unknown): void {
    switch (method) {
      case 'textDocument/publishDiagnostics': {
        const p = params as { uri?: string; diagnostics?: Diagnostic[] };
        if (p?.uri) this.opts.onDiagnostics(p.uri, p.diagnostics ?? []);
        return;
      }
      case 'window/logMessage':
      case 'window/showMessage': {
        const p = params as { message?: string };
        if (p?.message) this.opts.onLog?.(p.message);
        return;
      }
      default:
        // telemetry, progress updates, etc.: nothing to do.
        return;
    }
  }

  private async handleServerRequest(
    id: number | string,
    method: string,
    params: unknown,
  ): Promise<void> {
    let result: unknown = null;
    switch (method) {
      case 'workspace/configuration': {
        // Answer every requested section with an empty object: no editor-side
        // configuration exists in v1.
        const p = params as { items?: unknown[] } | undefined;
        const count = p?.items?.length ?? 0;
        result = new Array(count).fill(null).map(() => ({}));
        break;
      }
      case 'client/registerCapability':
      case 'client/unregisterCapability':
      case 'window/workDoneProgress/create':
        result = null;
        break;
      default:
        this.opts.onLog?.(`unhandled server request: ${method}`);
        result = null;
    }
    await this.sendResponse(id, result);
  }

  private sendResponse(id: number | string, result: unknown): void {
    const ws = this.ws;
    if (!ws || ws.readyState !== WebSocket.OPEN) return;
    ws.send(JSON.stringify({ jsonrpc: '2.0', id, result }));
  }

  private request<T>(method: string, params: unknown): Promise<T> {
    return this.sendRequest(method, params) as Promise<T>;
  }

  private sendRequest(method: string, params: unknown): Promise<unknown> {
    const ws = this.ws;
    if (!ws || ws.readyState !== WebSocket.OPEN) {
      return Promise.reject(new Error('language server is not connected'));
    }
    const id = this.nextId++;
    const promise = new Promise<unknown>((resolve, reject) => {
      this.pending.set(id, { resolve, reject });
    });
    // A server that never answers must not hang the UI forever: resolve with
    // nothing rather than rejecting, so "no result" stays the common path.
    const timer = setTimeout(() => {
      const entry = this.pending.get(id);
      if (entry) {
        this.pending.delete(id);
        entry.resolve(null);
      }
    }, 15_000);
    promise.finally(() => clearTimeout(timer));
    ws.send(JSON.stringify({ jsonrpc: '2.0', id, method, params }));
    return promise;
  }

  private async sendNotification(method: string, params: unknown): Promise<void> {
    const ws = this.ws;
    if (!ws || ws.readyState !== WebSocket.OPEN) return;
    ws.send(JSON.stringify({ jsonrpc: '2.0', method, params }));
  }

  private rejectAll(error: Error): void {
    for (const pending of this.pending.values()) pending.reject(error);
    this.pending.clear();
  }

  private setState(state: LspState, info?: LspServerInfo, error?: string): void {
    this.state = state;
    this.opts.onState(state, info ?? this.info ?? undefined);
    if (error) this.opts.onLog?.(error);
  }
}

function basename(path: string): string {
  const idx = path.lastIndexOf('/');
  return idx >= 0 && idx < path.length - 1 ? path.slice(idx + 1) : path;
}

/** Percent-encode each path segment so '#' and friends survive the round trip. */
function toFileUri(path: string): string {
  return 'file://' + path.split('/').map(encodeURIComponent).join('/');
}
