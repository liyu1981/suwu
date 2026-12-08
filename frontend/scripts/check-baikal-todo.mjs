// Baikal TODO board model checks; run with Node 22+ type stripping.
//
// The drawer is a thin shell over lib/baikalTodo, so pinning the model here
// covers the parts a headless test can reason about: the status vocabulary and
// its markers, filtering, the two view orders, grouping, the board configuration
// round-trip, and the height clamp.
import assert from 'node:assert/strict';
import {
  TODO_CARD_MIN,
  TODO_HEIGHT_DEFAULT,
  TODO_STATUSES,
  clampTodoHeight,
  defaultStatuses,
  filterTodos,
  orderTodos,
  parseStatuses,
  readTodoHeight,
  serializeStatuses,
  statusForMarker,
  statusLabelKey,
  statusTone,
  todoHeightFloor,
  TODO_STATUS_EMOJI,
  ticketNumber,
  EMPTY_DRAFT,
  emptyDraft,
  isEmptyDraft,
  mergeDraft,
  rekey,
  subtract,
} from '../src/lib/baikalTodo.ts';

const item = (over = {}) => ({
  id: '0-00000000',
  ordinal: 1,
  line: 1,
  status: 'open',
  text: 'first',
  ...over,
});

// ── status vocabulary ────────────────────────────────────────────────────────
// Display order: Review leads, then the work still waiting, then Open, then
// Done at the far right where it only shows if you turn it on.
assert.deepEqual(
  [...TODO_STATUSES],
  ['review', 'blocked', 'doing', 'open', 'done', 'cancelled'],
  'cancelled sits after done: both are terminal, one is finished and one is not',
);
assert.equal(statusForMarker(' '), 'open');
assert.equal(statusForMarker('/'), 'doing');
assert.equal(statusForMarker('!'), 'blocked');
assert.equal(statusForMarker('>'), 'review');
assert.equal(statusForMarker('x'), 'done');
assert.equal(statusForMarker('X'), 'done');
// Unknown markers display as Open and are never rewritten by the UI.
// `[-]` is cancelled — GFM never emits it, so it comes from the line scan.
assert.equal(statusForMarker('-'), 'cancelled');
assert.equal(statusForMarker('z'), 'open');
assert.equal(statusForMarker(''), 'open');

// Every status has a label key and a tone; unknown statuses fall back to open
// rather than rendering an empty chip.
for (const status of TODO_STATUSES) {
  assert.equal(statusLabelKey(status), `baikal.todo.status.${status}`);
  assert.ok(statusTone(status).chip, `no chip tone for ${status}`);
  assert.ok(statusTone(status).dot, `no dot tone for ${status}`);
}
assert.equal(statusLabelKey('nope'), 'baikal.todo.status.open');
assert.deepEqual(statusTone('nope'), statusTone('open'));

// Every status carries an emoji, they are all different, and they are literal
// characters (not escapes) so the file reads as what the chip shows.
for (const status of TODO_STATUSES) {
  const emoji = TODO_STATUS_EMOJI[status];
  assert.ok(emoji, `no emoji for ${status}`);
  // A single code point: the spread counts them, `.length` counts UTF-16 units,
  // so a surrogate-pair emoji reads 1 and 2.
  assert.equal([...emoji].length, 1, `${status} emoji must be a single code point`);
}
assert.equal(
  new Set(TODO_STATUSES.map((s) => TODO_STATUS_EMOJI[s])).size,
  TODO_STATUSES.length,
  'two statuses share an emoji',
);
assert.equal(TODO_STATUS_EMOJI.open, '\u{1F532}');
assert.equal(TODO_STATUS_EMOJI.done, '\u2705');
assert.equal(TODO_STATUS_EMOJI.blocked, '\u26D4');
assert.equal(TODO_STATUS_EMOJI.cancelled, '\u274C');
assert.equal(TODO_STATUS_EMOJI.review, '\u{1F440}');
assert.equal(TODO_STATUS_EMOJI.doing, '\u{1F504}');

// ── ticket numbers ───────────────────────────────────────────────────────────
assert.equal(ticketNumber(5), '#05');
assert.equal(ticketNumber(12), '#12');
assert.equal(ticketNumber(1), '#01');
assert.equal(ticketNumber(0), '#00');
assert.equal(ticketNumber(-3), '#00');
assert.equal(ticketNumber(Number.NaN), '#00');
assert.equal(ticketNumber(1.9), '#01');

// ── filtering ────────────────────────────────────────────────────────────────
const board = [
  item({ id: 'a', ordinal: 1, text: 'Write the migration notes', status: 'open' }),
  item({ id: 'b', ordinal: 2, text: 'Fix the **login** redirect', status: 'doing' }),
  item({ id: 'c', ordinal: 3, text: 'Waiting for design', status: 'blocked' }),
  item({ id: 'd', ordinal: 4, text: 'Tag v0.2.0', status: 'done' }),
];

assert.deepEqual(filterTodos(board).map((i) => i.id), ['a', 'b', 'c', 'd'], 'no filter keeps all');
assert.deepEqual(
  filterTodos(board, { text: 'LOGIN' }).map((i) => i.id),
  ['b'],
  'text filter is case-insensitive and matches inline markdown',
);
assert.deepEqual(
  filterTodos(board, { text: '   ' }).map((i) => i.id),
  ['a', 'b', 'c', 'd'],
  'a blank filter is no filter',
);
assert.deepEqual(
  filterTodos(board, { statuses: new Set(['done']) }).map((i) => i.id),
  ['d'],
);
assert.deepEqual(
  filterTodos(board, { statuses: new Set(['open', 'blocked']) }).map((i) => i.id),
  ['a', 'c'],
  'multiple statuses are OR-ed',
);
// A set is taken literally, even when it is empty: clearing every status shows
// nothing rather than quietly showing everything. Omitting the field is the
// only "no status filter".
assert.deepEqual(filterTodos(board, { statuses: new Set() }), [], 'an empty status set matches nothing');
assert.deepEqual(
  filterTodos(board, {}).map((i) => i.id),
  ['a', 'b', 'c', 'd'],
  'omitting statuses means no status filter',
);

// The fresh-board default: everything but done.
const fresh = defaultStatuses();
assert.deepEqual(
  [...fresh],
  ['review', 'blocked', 'doing', 'open'],
  'default = board order minus the two terminal states',
);
assert.equal(fresh.has('review'), true, 'review is in the default and leads it');
assert.equal(fresh.has('done'), false, 'done starts filtered out');
assert.equal(fresh.has('cancelled'), false, 'cancelled starts filtered out');
assert.equal(fresh.size, 4);
assert.deepEqual(
  filterTodos(board, { statuses: defaultStatuses() }).map((i) => i.id),
  ['a', 'b', 'c'],
  'the default hides done and cancelled and keeps the rest',
);
assert.deepEqual(
  filterTodos(board, { text: 'v0', statuses: new Set(['done']) }).map((i) => i.id),
  ['d'],
  'text and status filters combine',
);
assert.deepEqual(
  filterTodos(board, { text: 'zzz' }),
  [],
  'a filter that matches nothing yields an empty list',
);

// ── view order ───────────────────────────────────────────────────────────────
const shuffled = [
  item({ id: 'done1', status: 'done', ordinal: 1 }),
  item({ id: 'open1', status: 'open', ordinal: 2 }),
  item({ id: 'doing1', status: 'doing', ordinal: 3 }),
  item({ id: 'open2', status: 'open', ordinal: 4 }),
];

assert.deepEqual(
  orderTodos(shuffled, 'file').map((i) => i.id),
  ['done1', 'open1', 'doing1', 'open2'],
  'file order is the identity',
);
assert.deepEqual(
  orderTodos(shuffled, 'status').map((i) => i.id),
  ['doing1', 'open1', 'open2', 'done1'],
  'status order follows the board order and keeps file order inside a group',
);
assert.deepEqual(
  orderTodos([], 'status'),
  [],
  'ordering an empty board is not an error',
);

// The list is never grouped: a status is a chip on the card, not a column, so
// the only thing that decides where a ticket sits is the order above.

// ── stored board configuration ───────────────────────────────────────────────
assert.deepEqual(serializeStatuses(new Set(['done', 'open'])), ['open', 'done']);
assert.deepEqual(serializeStatuses(new Set()), []);
assert.deepEqual([...parseStatuses(['done', 'bogus', 'open'])], ['open', 'done']);
assert.deepEqual([...parseStatuses(undefined)], []);
assert.deepEqual([...parseStatuses('nope')], []);
assert.deepEqual([...parseStatuses(['x'])], []);

// ── drawer height ────────────────────────────────────────────────────────────
assert.equal(TODO_HEIGHT_DEFAULT, 290);
assert.equal(clampTodoHeight(290, 900), 290, 'the default is inside the clamp');
assert.equal(clampTodoHeight(100, 900), 290, 'never below the 290px floor');
assert.equal(clampTodoHeight(900, 900), 630, 'never above 70% of the content area');
assert.equal(clampTodoHeight(5000, 100), 290, 'a tiny content area still floors at 290');
assert.equal(clampTodoHeight(Number.NaN, 900), TODO_HEIGHT_DEFAULT);

assert.equal(readTodoHeight(null), TODO_HEIGHT_DEFAULT);
assert.equal(readTodoHeight(''), TODO_HEIGHT_DEFAULT);
assert.equal(readTodoHeight('garbage'), TODO_HEIGHT_DEFAULT);
assert.equal(readTodoHeight('-5'), TODO_HEIGHT_DEFAULT);
// A height stored by an older build must not reopen the strip half a card tall.
assert.equal(readTodoHeight('250'), 290, 'a stale value is floored');
assert.equal(readTodoHeight('320'), 320);
assert.equal(readTodoHeight('320.6'), 321);

// The floor follows the measured chrome, because the header is one line on a
// wide tile and wraps on a narrow one — a fixed 290 clipped the card on a phone.
assert.equal(TODO_CARD_MIN, 224, 'the card is the 1:1 w-56 ticket');
assert.equal(todoHeightFloor(0), 290, 'unmeasured chrome falls back to the base');
assert.equal(todoHeightFloor(41), 290, 'one header row already fits in the base');
assert.equal(todoHeightFloor(73), 319, 'two header rows push the floor up');
assert.equal(todoHeightFloor(110), 356, 'header plus the conflict banner');
assert.equal(todoHeightFloor(-10), 290, 'a bad measurement cannot lower the floor');

// A dragged or stored height below the measured floor is lifted, and the card
// is never smaller than the 246px it needs (224 card + 16 row pad + 6 handle).
assert.equal(clampTodoHeight(290, 900, 73), 319, '290 with a two-row header');
assert.equal(clampTodoHeight(500, 900, 73), 500, 'above the floor it is untouched');
assert.equal(clampTodoHeight(200, 900, 110), 356, 'dragging below the floor snaps up');
assert.equal(readTodoHeight('250', 73), 319, 'a stale value is re-floored too');
assert.equal(
  todoHeightFloor(73) - 73,
  TODO_CARD_MIN + 22,
  'chrome + card + row padding + handle is what the floor guarantees',
);

console.log('check-baikal-todo: ok');

// ── the save queue's pure half ───────────────────────────────────────────────
// Draft -> merge -> confirm -> re-key is the whole optimistic cycle; it lives in
// the model so a fast typist's data cannot be lost by a refactor nobody tests.

const draft = (over = {}) => ({
  updates: new Map(),
  creates: [],
  deletes: new Set(),
  ...over,
});

const base = [
  item({ id: 'a', ordinal: 1, text: 'alpha', status: 'open' }),
  item({ id: 'b', ordinal: 2, text: 'beta', status: 'done' }),
];

// merge: server truth with the local draft laid over it.
assert.deepEqual(
  mergeDraft(base, draft()).map((i) => i.id),
  ['a', 'b'],
  'an empty draft is the identity',
);
assert.deepEqual(
  mergeDraft(base, draft({ updates: new Map([['a', { status: 'blocked' }]]) })).map(
    (i) => `${i.id}:${i.status}`,
  ),
  ['a:blocked', 'b:done'],
  'a pending status flip is visible before the server answers',
);
assert.deepEqual(
  mergeDraft(base, draft({ deletes: new Set(['a']) })).map((i) => i.id),
  ['b'],
  'a pending delete disappears immediately',
);
const withCreate = mergeDraft(
  base,
  draft({ creates: [{ tmpId: 'tmp-1', text: 'new', status: 'doing' }] }),
);
assert.equal(withCreate.length, 3, 'a pending create appears on the board');
// A create is written at the head of the file, so it is shown first and the
// numbers are the ones the save will leave behind — no jump when it answers.
assert.equal(withCreate[0].id, 'tmp-1', 'a create is shown at the head');
assert.equal(withCreate[0].ordinal, 1, 'the new ticket is #01');
assert.equal(withCreate[0].text, 'new');
assert.equal(withCreate[1].id, 'a', 'the old tickets follow');
assert.equal(withCreate[1].ordinal, 2, 'everything behind the insert shifts');
assert.equal(withCreate[2].ordinal, 3, 'including the last');

// With nothing to insert the server's ordinals are already the file's, so a
// delete alone must not renumber the survivors.
assert.equal(mergeDraft(base, draft({ deletes: new Set(['a']) }))[0].ordinal, 2);

// subtract: only what the server confirmed is dropped; a second keystroke
// during the write survives.
const sent = draft({ updates: new Map([['a', { text: 'one' }]]) });
const duringFlight = draft({
  updates: new Map([
    ['a', { text: 'one' }],
    ['b', { status: 'open' }],
  ]),
});
const left = subtract(duringFlight, sent);
assert.deepEqual([...left.updates.keys()], ['b'], 'the confirmed edit is gone');
assert.equal(left.updates.get('b').status, 'open', 'the newer edit is kept');

const sentCreate = draft({ creates: [{ tmpId: 'tmp-1', text: 'new', status: 'doing' }] });
const stillCreating = draft({
  creates: [
    { tmpId: 'tmp-1', text: 'new', status: 'doing' },
    { tmpId: 'tmp-2', text: 'later', status: 'open' },
  ],
});
assert.deepEqual(
  subtract(stillCreating, sentCreate).creates.map((c) => c.tmpId),
  ['tmp-2'],
  'a confirmed create is dropped, a newer one is not',
);

// rekey: ids change when a ticket's bytes change, so surviving edits move.
const after = [
  item({ id: 'a2', ordinal: 1, text: 'alpha', status: 'open' }),
  item({ id: 'b2', ordinal: 2, text: 'beta', status: 'done' }),
];
const rekeyed = rekey(
  draft({
    updates: new Map([
      ['a', { text: 'typed' }],
      ['b', { status: 'open' }],
    ]),
    deletes: new Set(['a']),
  }),
  { a: 'a2', b: 'b2' },
  after,
);
assert.deepEqual([...rekeyed.updates.keys()], ['b2'], 'surviving edits move to the new id');
assert.deepEqual([...rekeyed.deletes], ['a2'], 'a delete moves too');
assert.equal(rekeyed.updates.get('b2').status, 'open');

// An id the server no longer has (deleted by this very batch) is dropped rather
// than resent against a file that no longer contains it.
const gone = rekey(draft({ updates: new Map([['a', { text: 'x' }]]) }), {}, after);
assert.deepEqual([...gone.updates.keys()], [], 'an unknown id is dropped, not guessed');

// An edit for a temp id is never re-keyed: it is not on the server yet.
const tempKept = rekey(
  draft({ creates: [{ tmpId: 'tmp-9', text: 'x', status: 'open' }] }),
  { a: 'a2' },
  after,
);
assert.deepEqual(tempKept.creates.map((c) => c.tmpId), ['tmp-9'], 'pending creates survive');

assert.equal(isEmptyDraft(emptyDraft()), true);
assert.equal(isEmptyDraft(draft()), true);
assert.equal(isEmptyDraft(base && draft({ updates: new Map([['a', {}]]) })), false);

console.log('check-baikal-todo: save queue ok');
