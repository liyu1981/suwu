/**
 * Note — server sync policy: what one poll does with two copies of the document.
 *
 * Pure, so `node --test` can cover the decision without a browser; main.js only
 * carries out the plan (adopt the merged document, push it back). The rule is
 * model.mergeDocs's "newer edit per slot", which is what lets a phone and a
 * desktop edit at the same time without either losing a word.
 *
 * Public file: never put secrets here (docs/EXTENSION_API_PLAN.md §2.8).
 */

import { mergeDocs } from "./model.js";

/**
 * Do two documents hold the same notes?
 *
 * `active` and per-slot edit times are left out on purpose: which chip is open
 * is this browser's business, and two copies that agree on every note do not
 * need a write just because their clocks were read at different moments.
 */
export function sameNotes(a, b) {
  if (!a || !b) return false;
  return JSON.stringify(a.notes) === JSON.stringify(b.notes);
}

/**
 * Decide what one sync round should do.
 *
 * A merged document that differs from what is on screen has to be adopted; one
 * that differs from the server copy has to be written back. Both can be true —
 * each side was newer somewhere. Neither being true is the common case: the two
 * copies already agree, and a poll costs one GET and no write.
 *
 * @param {object} local the document in the editor
 * @param {object} server a validated server record
 * @returns {{ doc: object, adopt: boolean, push: boolean }}
 */
export function planSync(local, server) {
  const doc = mergeDocs(local, server);
  return {
    doc,
    /** The merged notes differ from what this browser shows. */
    adopt: !sameNotes(doc, local),
    /** The merged notes differ from what the server holds. */
    push: !sameNotes(doc, server),
  };
}
