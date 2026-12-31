import { fetchJson, postJson, putJson } from './api';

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

/** How the server resolved a toolchain binary: pinned by the user in the
 * toolpaths store, pinned by a SUWU_* env var, on the daemon's PATH, found
 * by probing well-known install locations, or not found at all. */
export type LspToolSource = 'user' | 'env' | 'path' | 'detected' | 'missing';

/** One toolchain binary (rustc, cargo, go, zig) a server's `requires`
 * strings reference, resolved against the server's machine. The daemon often
 * runs under systemd with a minimal PATH, so "not on PATH" does not mean
 * "not installed" — see docs/lsp_toolchain_resolution_plan.md. */
export interface LspToolStatus {
  key: string;
  /** Absolute path when resolved; empty when missing. */
  path: string;
  source: LspToolSource;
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
  /** Toolchain binaries the `requires` strings reference, resolved on the
   * server. Absent or empty when the server declares none. */
  tools?: LspToolStatus[];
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

/** User overrides for toolchain binary locations (rustc, cargo, go, zig),
 * stored server-side so the daemon can honour them across browsers.
 * docs/lsp_toolchain_resolution_plan.md §2. */
export async function fetchLspToolpaths(): Promise<Record<string, string>> {
  const data = await fetchJson<{ toolpaths: Record<string, string> | null }>(
    '/api/lsp/servers/toolpaths',
  );
  return data.toolpaths ?? {};
}

/** Replace the whole override map; an empty map clears it. The server
 * validates every path (absolute, existing, executable) and rejects the
 * request with 400 otherwise. */
export async function saveLspToolpaths(
  toolpaths: Record<string, string>,
): Promise<Record<string, string>> {
  const data = await putJson<{ toolpaths: Record<string, string> | null }>(
    '/api/lsp/servers/toolpaths',
    { toolpaths },
  );
  return data.toolpaths ?? {};
}
