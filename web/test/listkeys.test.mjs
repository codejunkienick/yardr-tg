import assert from "node:assert/strict";
import { after, before, describe, test } from "node:test";
import { createServer } from "vite";

class El {
  constructor(name, { hidden = false, within = "" } = {}) {
    this.name = name;
    this.hidden = hidden;
    this.within = within;
  }
  getClientRects() {
    return this.hidden ? [] : [{}];
  }
  hasAttribute() {
    return false;
  }
  focus() {
    doc.activeElement = this;
  }
  closest(sel) {
    return this.within && sel.includes(this.within) ? this : null;
  }
}
const doc = {
  activeElement: null,
  open: false,
  querySelector: () => (doc.open ? {} : null),
};
globalThis.HTMLElement = El;
globalThis.document = doc;
globalThis.window = {};

describe("listKeys", () => {
  let vite;
  let listKeys;
  let escapeBack;
  before(async () => {
    vite = await createServer({
      root: new URL("..", import.meta.url).pathname,
      logLevel: "silent",
      server: { middlewareMode: true, hmr: false },
    });
    ({ listKeys, escapeBack } = await vite.ssrLoadModule("/src/listKeys.ts"));
  });
  after(() => vite?.close());

  const rows = [
    new El("a"),
    new El("hidden", { hidden: true }),
    new El("b"),
    new El("c"),
  ];
  const list = Object.assign(new El("list"), { querySelectorAll: () => rows });
  const press = (key, extra = {}) => {
    const e = {
      key,
      currentTarget: list,
      target: new El("t"),
      prevented: false,
      ...extra,
    };
    e.preventDefault = () => {
      e.prevented = true;
    };
    let help = 0;
    listKeys(e, () => help++);
    return { e, help };
  };

  test("arrows and J/K move focus across visible rows, clamped", () => {
    doc.activeElement = null;
    press("j");
    assert.equal(doc.activeElement.name, "a");
    press("ArrowDown");
    assert.equal(doc.activeElement.name, "b");
    press("j");
    press("j");
    assert.equal(doc.activeElement.name, "c");
    press("k");
    assert.equal(doc.activeElement.name, "b");
    doc.activeElement = null;
    press("ArrowUp");
    assert.equal(doc.activeElement.name, "c");
  });

  test("Enter and action keys are left alone; ? opens help", () => {
    for (const key of ["Enter", "r", "x", "Escape"])
      assert.equal(press(key).e.prevented, false);
    const { e, help } = press("?");
    assert.equal(help, 1);
    assert.equal(e.prevented, true);
  });

  test("shifted navigation is ignored while ? keeps its own Shift", () => {
    doc.activeElement = rows[0];
    for (const key of ["ArrowDown", "ArrowUp", "j", "k"]) {
      const { e } = press(key, { shiftKey: true });
      assert.equal(e.prevented, false);
    }
    assert.equal(doc.activeElement.name, "a");
    const { e, help } = press("?", { shiftKey: true });
    assert.equal(help, 1);
    assert.equal(e.prevented, true);
  });

  test("editable, IME, modified, modal and viewer events are ignored", () => {
    doc.activeElement = rows[0];
    for (const extra of [
      { target: new El("i", { within: "input" }) },
      { target: new El("d", { within: "dialog" }) },
      { target: new El("v", { within: "[data-viewer]" }) },
      { isComposing: true },
      { keyCode: 229 },
      { ctrlKey: true },
      { metaKey: true },
      { altKey: true },
      { defaultPrevented: true },
    ]) {
      const { e, help } = press("?", extra);
      assert.deepEqual(
        [e.prevented, help, press("j", extra).e.prevented],
        [false, 0, false],
      );
    }
    doc.open = true;
    assert.equal(press("j").e.prevented, false);
    doc.open = false;
    assert.equal(doc.activeElement.name, "a");
  });

  test("Escape is Back unless a form, IME or open dialog owns it", () => {
    let backs = 0;
    const esc = (extra = {}) => {
      const e = { key: "Escape", target: new El("t"), ...extra };
      e.preventDefault = () => {};
      escapeBack(e, () => backs++);
    };
    esc();
    esc({ key: "j" });
    esc({ target: new El("i", { within: "textarea" }) });
    esc({ isComposing: true });
    doc.open = true;
    esc();
    doc.open = false;
    assert.equal(backs, 1);
  });
});
