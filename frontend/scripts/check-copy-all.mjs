// "Copy all text" checks; run with Node 22+ type stripping.
//
// The status bar's copy-all button flattens the terminal buffer — scrollback
// plus the visible screen — into plain text. The flattening is pure logic
// (wrapped-line joins, trailing-space and trailing-blank-line handling), so
// it is pinned here without a browser.
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { termBufferText } from '../src/lib/termBuffer.ts';

const line = (text, isWrapped = false) => ({
  translateToString: () => text,
  isWrapped,
});

// An empty buffer copies as an empty string, not a page of newlines.
assert.equal(termBufferText(() => undefined, -1), '', 'an empty buffer is empty');
assert.equal(termBufferText((i) => line(i === 0 ? 'x' : ''), 5), 'x', 'trailing blanks are dropped');

// Trailing spaces never ride along: a paste should not carry the grid's padding.
const padded = (i) => ({ translateToString: (trim) => (trim ? ['a', 'b'][i] : ['a   ', 'b'][i]), isWrapped: false });
assert.equal(termBufferText(padded, 1), 'a\nb', 'trailing whitespace is trimmed');

// A hard-wrapped paragraph stays one logical line.
assert.equal(
  termBufferText((i) => line(['hello ', 'world'][i], i === 1), 1),
  'hello world',
  'wrapped lines join back together',
);
assert.equal(
  termBufferText((i) => line(['one', 'two', ''][i], i === 1), 2),
  'onetwo',
  'a wrapped line followed by a blank trailing line still joins',
);

// Missing lines past the buffer end read as empty, never throw.
assert.equal(termBufferText((i) => (i === 0 ? line('a') : undefined), 2), 'a', 'gaps read as empty');

// ── the toolbar wires it up ─────────────────────────────────────────────
// The button lives in the shared TermToolbar, so the shell tile and the
// Baikal terminal both get it; pin the wiring so neither can lose it quietly.
const toolbar = readFileSync(
  new URL('../src/components/term/TermToolbar.tsx', import.meta.url),
  'utf8',
);
assert.match(toolbar, /termBufferText\(/, 'the toolbar flattens the buffer with termBufferText');
assert.match(toolbar, /buf\.length - 1/, 'copy-all covers the whole buffer, not just the viewport');
assert.match(toolbar, /<CopyAllIcon/, 'copy-all has its own icon, distinct from selection mode');
assert.match(toolbar, /t\('terminal\.copyAll'\)/, 'copy-all is labelled from the locale files');

console.log('copy-all: all assertions passed');