/**
 * Note — sync policy: what one poll decides.
 *
 * The interesting cases are the ones a phone and a desktop in the same second
 * produce: one side newer in one slot, the other side newer in another. The
 * merged document must then be both adopted and pushed.
 */

import test from "node:test";
import assert from "node:assert/strict";

import { emptyDoc, makeLine, textOf } from "../src/model.js";
import { planSync, sameNotes } from "../src/sync.js";

/** A document with `patch` = { slot: [text, editTime] } applied. */
function doc(patch = {}, active = 0) {
  const d = emptyDoc();
  for (const [slot, [text, at]] of Object.entries(patch)) {
    const i = Number(slot);
    d.notes[i].l = [makeLine(text)];
    d.at[i] = at;
  }
  d.active = active;
  return d;
}

test("two copies that agree need neither an adopt nor a push", () => {
  const local = doc({ 0: ["same", 100], 3: ["also", 200] });
  const server = doc({ 0: ["same", 100], 3: ["also", 200] }, 4);
  const plan = planSync(local, server);
  assert.equal(plan.adopt, false);
  assert.equal(plan.push, false);
});

test("a newer server note is adopted, not written back", () => {
  const local = doc({ 0: ["old", 100] });
  const server = doc({ 0: ["new", 200] });
  const plan = planSync(local, server);
  assert.equal(plan.adopt, true);
  assert.equal(plan.push, false);
  assert.equal(textOf(plan.doc.notes[0]), "new");
  assert.equal(plan.doc.at[0], 200);
});

test("a newer local note is pushed, not replaced on screen", () => {
  const local = doc({ 0: ["new", 200] });
  const server = doc({ 0: ["old", 100] });
  const plan = planSync(local, server);
  assert.equal(plan.adopt, false);
  assert.equal(plan.push, true);
  assert.equal(textOf(plan.doc.notes[0]), "new");
});

test("each side newer somewhere: the merge is both adopted and pushed", () => {
  const local = doc({ 0: ["phone edit", 300], 1: ["desktop copy", 100] });
  const server = doc({ 0: ["stale", 100], 1: ["desktop edit", 200] });
  const plan = planSync(local, server);
  assert.equal(plan.adopt, true, "slot 1 changed under us");
  assert.equal(plan.push, true, "slot 0 has to go up");
  assert.equal(textOf(plan.doc.notes[0]), "phone edit");
  assert.equal(textOf(plan.doc.notes[1]), "desktop edit");
});

test("an empty browser adopts a server note even without timestamps", () => {
  const local = emptyDoc();
  const server = doc({ 2: ["from the server", 0] });
  const plan = planSync(local, server);
  assert.equal(plan.adopt, true);
  assert.equal(plan.push, false);
  assert.equal(textOf(plan.doc.notes[2]), "from the server");
});

test("an empty server slot never replaces a note somebody wrote", () => {
  const local = doc({ 4: ["mine", 0] });
  const server = emptyDoc();
  const plan = planSync(local, server);
  assert.equal(plan.adopt, false);
  assert.equal(plan.push, true);
  assert.equal(textOf(plan.doc.notes[4]), "mine");
});

test("the open chip is local UI state: it alone never causes a write", () => {
  const local = doc({ 0: ["x", 10] }, 2);
  const server = doc({ 0: ["x", 10] }, 5);
  assert.equal(sameNotes(local, server), true);
  const plan = planSync(local, server);
  assert.equal(plan.adopt, false);
  assert.equal(plan.push, false);
});
