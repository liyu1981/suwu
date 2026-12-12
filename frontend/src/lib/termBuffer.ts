/**
 * Plain-text extraction from an xterm buffer, for the status bar's
 * "copy all" action: the whole conversation — every scrollback line plus the
 * visible screen — as text that pastes cleanly anywhere.
 */

/** The slice of xterm's `IBufferLine` the extraction uses. */
export interface TermLineLike {
  /** The line's text; `trimRight` drops trailing spaces, which a paste never wants. */
  translateToString(trimRight?: boolean): string;
  /** True when this line continues the previous one (hard-wrapped output). */
  readonly isWrapped: boolean;
}

/**
 * Flatten the buffer from its oldest line through `endLine` (inclusive) into
 * plain text. Wrapped continuation lines are joined back onto the line they
 * wrap, so a paragraph the terminal broke at the grid width stays one line.
 * Trailing empty lines are dropped: a prompt with nothing after it should not
 * paste as a page of newlines.
 */
export function termBufferText(
  getLine: (index: number) => TermLineLike | undefined,
  endLine: number,
): string {
  const lines: string[] = [];
  for (let index = 0; index <= endLine; index += 1) {
    const line = getLine(index);
    const text = line?.translateToString(true) ?? '';
    if (lines.length > 0 && line?.isWrapped) {
      lines[lines.length - 1] += text;
      continue;
    }
    lines.push(text);
  }
  while (lines.length > 0 && lines[lines.length - 1] === '') lines.pop();
  return lines.join('\n');
}
