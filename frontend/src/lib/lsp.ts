import { fetchJson, postJson } from './api';

/**
 * The Code Explorer's language servers. These are not tools: they install
 * under ~/.suwu/lib/lsp (never onto PATH) and only run while a code tile has
 * LSP switched on (docs/code_explorer_lsp_support_plan.md §4a). Everything
 * here is server state: installing is a POST the server performs and the
 * page re-reads the truth afterwards.
 */

export type LspState = 'installed' | 'update' | 'missing' | 'unsupported' | 'unmanaged';

/** One install, as the server recorded it. */
export interface LspStamp {
  schema: number;
  name: string;
  version: string;
  goos: string;
  goarch: string;
  installedAt: string;
  source?: string;
  sha256?: string;
  bin: string;
}

/** One catalog entry resolved against this machine. */
export interface LspServerStatus {
  name: string;
  label: string;
  version: string;
  summary: string;
  homepage: string;
  license: string;
  /** Monaco language ids this server serves. */
  languages: string[];
  /** Display prerequisites (a Go SDK, a Zig toolchain), never installed here. */
  requires?: string[];
  /** False when a prerequisite is missing on this machine. */
  requiresMet: boolean;
  notes?: string;
  state: LspState;
  /** False when the catalog lists no asset for this platform. */
  available: boolean;
  url?: string;
  installed?: LspStamp;
  path: string;
  platforms: string[];
}

export interface LspServersResponse {
  os: string;
  arch: string;
  libDir: string;
  servers: LspServerStatus[];
}

export interface LspInstallResult {
  name: string;
  version: string;
  dir: string;
  skipped: boolean;
  replaced: boolean;
}

export function fetchLspServers(): Promise<LspServersResponse> {
  return fetchJson<LspServersResponse>('/api/lsp/servers');
}

export function installLspServer(name: string): Promise<LspInstallResult> {
  return postJson<LspInstallResult>('/api/lsp/servers/install', { name });
}

export function uninstallLspServer(name: string): Promise<{ name: string; version: string }> {
  return postJson<{ name: string; version: string }>('/api/lsp/servers/uninstall', { name });
}
