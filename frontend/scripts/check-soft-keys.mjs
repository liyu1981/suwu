// Soft-input key and wheel byte checks; run with Node 22+ type stripping.
//
// The panel sends raw bytes, so the sequences are the contract: a wrong arrow
// moves the cursor in one app and prints ^[[A in another, and a wrong wheel
// button scrolls nothing. These are the values the two terminal tiles depend on.
import assert from 'node:assert/strict';
import {
  PAGE_DOWN_SEQUENCE,
  PAGE_UP_SEQUENCE,
  TAB_SEQUENCE,
  cursorSequence,
  softInputText,
  wheelSequence,
} from '../src/lib/termSoftKeys.ts';

// ── arrows: DECCKM picks the prefix, the letter never changes ────────────────
assert.equal(cursorSequence('up', false), '\u001b[A');
assert.equal(cursorSequence('down', false), '\u001b[B');
assert.equal(cursorSequence('right', false), '\u001b[C');
assert.equal(cursorSequence('left', false), '\u001b[D');
assert.equal(cursorSequence('up', true), '\u001bOA');
assert.equal(cursorSequence('down', true), '\u001bOB');
assert.equal(cursorSequence('right', true), '\u001bOC');
assert.equal(cursorSequence('left', true), '\u001bOD');

// ── the control keys a phone lacks ───────────────────────────────────────────
assert.equal(TAB_SEQUENCE, '\t', 'Tab is one control character, not four spaces');
assert.equal(PAGE_UP_SEQUENCE, '\u001b[5~', 'xterm PageUp');
assert.equal(PAGE_DOWN_SEQUENCE, '\u001b[6~', 'xterm PageDown');

// ── wheel: SGR 1006, 64 = up, 65 = down, 1-based cells ───────────────────────
assert.equal(wheelSequence('up', 1, 1), '\u001b[<64;1;1M');
assert.equal(wheelSequence('down', 12, 34), '\u001b[<65;12;34M');
// xterm's cursor can report 0; a cell index of 0 would be rejected by the
// application, so the sequence floors at 1.
assert.equal(wheelSequence('up', 0, 0), '\u001b[<64;1;1M');
assert.equal(wheelSequence('down', -3, 2), '\u001b[<65;1;2M');
assert.equal(wheelSequence('up', 7.9, 3.2), '\u001b[<64;7;3M', 'cells are integers');

// ── the text box ─────────────────────────────────────────────────────────────
assert.equal(softInputText('ls -la'), 'ls -la');
assert.equal(softInputText('  '), '  ', 'whitespace-only input is still data');
assert.equal(softInputText(''), null, 'an empty box sends nothing here');

console.log('check-soft-keys: ok');
