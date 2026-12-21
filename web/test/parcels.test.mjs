import assert from "node:assert/strict";
import { describe, test } from "node:test";
import { doc, El, install, List } from "./dom.mjs";
import { withVite } from "./vite.mjs";

install();

describe("row anchor", () => {
  let captureRowAnchor;
  let restoreRowAnchor;
  withVite(async (vite) => {
    ({ captureRowAnchor, restoreRowAnchor } =
      await vite.ssrLoadModule("/src/listKeys.ts"));
  });

  const rows = (tops) => tops.map(([id, top]) => new El(id, { id, top }));
  const body = new El("body");
  const button = new El("filter");

  test("capture keeps the focused row and offset, else null", () => {
    const list = new List(
      rows([
        ["a", 380],
        ["b", 450],
      ]),
      { top: 100, scrollTop: 280 },
    );
    doc.activeElement = list.rows[1];
    assert.deepEqual(captureRowAnchor(list), { id: "b", delta: 350, top: 280 });
    for (const active of [body, button, new El("noid", { top: 450 }), null]) {
      doc.activeElement = active;
      assert.equal(captureRowAnchor(list), null);
    }
    doc.activeElement = list.rows[0];
    assert.equal(captureRowAnchor(undefined), null);
  });

  test("restore re-anchors scroll and refocuses only a dropped row", () => {
    const anchor = { id: "b", delta: 350, top: 280 };
    // Reorder moved b up 62px with scroll kept: compensate exactly.
    let list = new List(
      rows([
        ["b", 388],
        ["a", 458],
      ]),
      { top: 100, scrollTop: 280 },
    );
    doc.activeElement = list.rows[0];
    restoreRowAnchor(list, anchor);
    assert.equal(list.scrollTop, 218);
    assert.equal(list.rows[0].focusedWith, undefined);
    // Same swap but focus fell to the body: focus returns without scrolling.
    list = new List(
      rows([
        ["b", 388],
        ["a", 458],
      ]),
      { top: 100, scrollTop: 280 },
    );
    doc.activeElement = body;
    restoreRowAnchor(list, anchor);
    assert.equal(list.scrollTop, 218);
    assert.deepEqual(list.rows[0].focusedWith, { preventScroll: true });
    // A settled row is left alone.
    list = new List(
      rows([
        ["a", 380],
        ["b", 450],
      ]),
      { top: 100, scrollTop: 280 },
    );
    doc.activeElement = list.rows[1];
    restoreRowAnchor(list, anchor);
    assert.equal(list.scrollTop, 280);
    assert.equal(list.rows[1].focusedWith, undefined);
    // A row that left the queue keeps the scroll and leaves focus alone.
    list = new List(rows([["a", 380]]), { top: 100, scrollTop: 342 });
    doc.activeElement = body;
    restoreRowAnchor(list, anchor);
    assert.equal(list.scrollTop, 280);
    assert.equal(doc.activeElement, body);
    assert.doesNotThrow(() => restoreRowAnchor(list, null));
    assert.doesNotThrow(() => restoreRowAnchor(undefined, anchor));
  });
});
