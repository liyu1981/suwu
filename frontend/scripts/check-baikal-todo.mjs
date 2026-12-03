// Baikal TODO board model checks; run with Node 22+ type stripping.
//
// The drawer is a thin shell over lib/baikalTodo, so pinning the model here
// covers the parts a headless test can reason about: the status vocabulary and
// its markers, filtering, the two view orders, grouping, the board configuration
// round-trip, and the height clamp.
import assert from 'node:assert/strict';
import {
  TODO_HEIGHT_DEFAULT,
  TODO_STATUSES,
  clampTodoHeight,
  filterTodos,
  groupByStatus,
  orderTodos,
  parseStatuses,
  readTodoHeight,
  serializeStatuses,
  statusForMarker,
  statusLabelKey,
  statusTone,
  ticketNumber,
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
assert.deepEqual([...TODO_STATUSES], ['open', 'doing', 'blocked', 'review', 'done']);
assert.equal(statusForMarker(' '), 'open');
assert.equal(statusForMarker('/'), 'doing');
assert.equal(statusForMarker('!'), 'blocked');
assert.equal(statusForMarker('>'), 'review');
assert.equal(statusForMarker('x'), 'done');
assert.equal(statusForMarker('X'), 'done');
// Unknown markers display as Open and are never rewritten by the UI.
assert.equal(statusForMarker('-'), 'open');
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
assert.deepEqual(
  filterTodos(board, { statuses: new Set() }).map((i) => i.id),
  ['a', 'b', 'c', 'd'],
  'an empty status set means no status filter',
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
  ['open1', 'open2', 'doing1', 'done1'],
  'status order groups by board order and keeps file order inside a group',
);
assert.deepEqual(
  orderTodos([], 'status'),
  [],
  'ordering an empty board is not an error',
);

// ── grouping ─────────────────────────────────────────────────────────────────
const lanes = groupByStatus(shuffled);
assert.deepEqual(
  lanes.map((lane) => lane.status),
  ['open', 'doing', 'done'],
  'lanes run in board order and skip statuses with no tickets',
);
assert.deepEqual(
  lanes.map((lane) => lane.items.map((i) => i.id)),
  [['open1', 'open2'], ['doing1'], ['done1']],
);
assert.deepEqual(groupByStatus([]), [], 'an empty board has no lanes');

// ── stored board configuration ───────────────────────────────────────────────
assert.deepEqual(serializeStatuses(new Set(['done', 'open'])), ['open', 'done']);
assert.deepEqual(serializeStatuses(new Set()), []);
assert.deepEqual([...parseStatuses(['done', 'bogus', 'open'])], ['open', 'done']);
assert.deepEqual([...parseStatuses(undefined)], []);
assert.deepEqual([...parseStatuses('nope')], []);
assert.deepEqual([...parseStatuses(['x'])], []);

// ── drawer height ────────────────────────────────────────────────────────────
assert.equal(TODO_HEIGHT_DEFAULT, 250);
assert.equal(clampTodoHeight(250, 900), 250, 'the default is inside the clamp');
assert.equal(clampTodoHeight(100, 900), 160, 'never below the 160px floor');
assert.equal(clampTodoHeight(900, 900), 630, 'never above 70% of the content area');
assert.equal(clampTodoHeight(5000, 100), 160, 'a tiny content area still floors at 160');
assert.equal(clampTodoHeight(Number.NaN, 900), TODO_HEIGHT_DEFAULT);

assert.equal(readTodoHeight(null), TODO_HEIGHT_DEFAULT);
assert.equal(readTodoHeight(''), TODO_HEIGHT_DEFAULT);
assert.equal(readTodoHeight('garbage'), TODO_HEIGHT_DEFAULT);
assert.equal(readTodoHeight('-5'), TODO_HEIGHT_DEFAULT);
assert.equal(readTodoHeight('320'), 320);
assert.equal(readTodoHeight('320.6'), 321);

console.log('check-baikal-todo: ok');
