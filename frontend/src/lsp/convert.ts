/**
 * Conversions between the LSP wire shapes and Monaco's editor types.
 *
 * Monaco positions are 1-based lines and 1-based columns; LSP positions are
 * 0-based. Everything crossing the bridge goes through here so the two never
 * mix.
 */

import * as monaco from 'monaco-editor';
import type {
  CompletionItem,
  Diagnostic,
  Hover,
  Location,
  MarkupContent,
} from 'vscode-languageserver-protocol';

/** Monaco's Uri.file() output is already a file:// URI; LSP uses the same. */
export function uriToString(uri: monaco.Uri): string {
  return uri.toString(true);
}

/** Decode a file:// URI back to a filesystem path. */
export function uriToPath(uri: string): string {
  if (!uri.startsWith('file://')) return uri;
  try {
    return decodeURIComponent(uri.slice('file://'.length));
  } catch {
    return uri.slice('file://'.length);
  }
}

export function lspPosition(position: monaco.Position): { line: number; character: number } {
  return { line: position.lineNumber - 1, character: position.column - 1 };
}

function lspRange(range: monaco.Range): {
  start: { line: number; character: number };
  end: { line: number; character: number };
} {
  return {
    start: { line: range.startLineNumber - 1, character: range.startColumn - 1 },
    end: { line: range.endLineNumber - 1, character: range.endColumn - 1 },
  };
}

function monacoRange(range: {
  start: { line: number; character: number };
  end: { line: number; character: number };
}): monaco.IRange {
  return {
    startLineNumber: range.start.line + 1,
    startColumn: range.start.character + 1,
    endLineNumber: range.end.line + 1,
    endColumn: range.end.character + 1,
  };
}

// ---- diagnostics -------------------------------------------------------------

const SEVERITY: Record<number, monaco.MarkerSeverity> = {
  1: monaco.MarkerSeverity.Error,
  2: monaco.MarkerSeverity.Warning,
  3: monaco.MarkerSeverity.Info,
  4: monaco.MarkerSeverity.Hint,
};

export function diagnosticsToMarkers(diagnostics: Diagnostic[]): monaco.editor.IMarkerData[] {
  return diagnostics.map((diagnostic) => {
    const range = diagnostic.range
      ? monacoRange(diagnostic.range)
      : { startLineNumber: 1, startColumn: 1, endLineNumber: 1, endColumn: 2 };
    const message =
      typeof diagnostic.message === 'string'
        ? diagnostic.message
        : (diagnostic.message?.value ?? '');
    let code: string | undefined;
    if (diagnostic.code !== undefined && diagnostic.code !== null) {
      code =
        typeof diagnostic.code === 'object'
          ? String((diagnostic.code as { value?: unknown }).value ?? '')
          : String(diagnostic.code);
    }
    return {
      severity: SEVERITY[diagnostic.severity ?? 1] ?? monaco.MarkerSeverity.Info,
      message,
      startLineNumber: range.startLineNumber,
      startColumn: range.startColumn,
      endLineNumber: range.endLineNumber,
      endColumn: range.endColumn,
      code,
      source: diagnostic.source ?? 'lsp',
      // LSP and Monaco tag numbering agrees on the two shared values.
      tags: diagnostic.tags as monaco.MarkerTag[] | undefined,
    };
  });
}

// ---- hover ---------------------------------------------------------------------

function markedToStrings(content: Hover['contents']): monaco.IMarkdownString[] {
  const parts = Array.isArray(content) ? content : [content];
  const out: monaco.IMarkdownString[] = [];
  for (const part of parts) {
    if (typeof part === 'string') {
      out.push({ value: part });
    } else if ('kind' in part) {
      const markup = part as MarkupContent;
      out.push({ value: markup.value ?? '' });
    } else {
      const marked = part as { language?: string; value: string };
      out.push({ value: '```' + (marked.language ?? '') + '\n' + marked.value + '\n```' });
    }
  }
  return out;
}

export function hoverToMonaco(hover: Hover | null): monaco.languages.Hover | null {
  if (!hover || !hover.contents) return null;
  const result: monaco.languages.Hover = {
    contents: markedToStrings(hover.contents),
  };
  if (hover.range) result.range = monacoRange(hover.range);
  return result;
}

// ---- completion ----------------------------------------------------------------

// LSP and Monaco share the CompletionItemKind and InsertTextFormat numbering
// (both follow the LSP spec), so the numeric fields pass through unchanged.
export function completionToMonaco(item: CompletionItem): monaco.languages.CompletionItem {
  const result: Record<string, unknown> = {
    label: item.label,
    kind: item.kind ?? 1,
    insertText: item.insertText ?? item.label,
    detail: item.detail,
    sortText: item.sortText,
    filterText: item.filterText,
  };
  // Servers that answer with an edit instead of a bare insertText: honour the
  // edit's text and range (Edit/AnnotatedTextEdit, or InsertReplaceEdit).
  const edit = item.textEdit as
    | { range?: unknown; newText?: unknown; insert?: unknown; replace?: unknown }
    | undefined;
  if (edit && typeof edit.newText === 'string') {
    result.insertText = edit.newText;
    if (edit.range) {
      result.range = monacoRange(edit.range as unknown as Parameters<typeof monacoRange>[0]);
    }
  } else if (edit && typeof edit.insert === 'string' && typeof edit.replace === 'string') {
    result.insertText = edit.insert;
    result.range = monacoRange(edit.replace as unknown as Parameters<typeof monacoRange>[0]);
  }
  if (item.documentation !== undefined && item.documentation !== null) {
    if (typeof item.documentation === 'string') {
      result.documentation = { value: item.documentation };
    } else {
      result.documentation = { value: (item.documentation as MarkupContent).value ?? '' };
    }
  }
  // Monaco's CompletionItem type demands a range, but providers routinely
  // omit it and the editor falls back to the word at the cursor; the cast
  // keeps that behaviour.
  return result as unknown as monaco.languages.CompletionItem;
}

export function completionListToMonaco(
  list: CompletionItem[] | { items: CompletionItem[]; isIncomplete?: boolean } | null,
): monaco.languages.CompletionList {
  if (!list) return { suggestions: [], incomplete: false };
  const items = Array.isArray(list) ? list : list.items;
  const incomplete = Array.isArray(list) ? false : (list.isIncomplete ?? false);
  return {
    suggestions: items.map(completionToMonaco),
    incomplete,
  };
}

// ---- definition ------------------------------------------------------------------

export interface DefinitionTarget {
  path: string;
  range: monaco.IRange;
}

export function definitionToTargets(locations: Location[] | null): DefinitionTarget[] {
  if (!locations) return [];
  return locations.map((location) => ({
    path: uriToPath(location.uri),
    range: monacoRange(location.range),
  }));
}

export { lspRange };
