// Minimal DOM doubles for list unit tests: just the members listKeys and the
// row anchor read (rects, focus, contains, querySelectorAll). No layout.
export class El {
  constructor(name, { hidden = false, within = "", id = "", top = 0 } = {}) {
    this.name = name;
    this.hidden = hidden;
    this.within = within;
    this.dataset = id ? { id } : {};
    this.rectTop = top;
    this.focusedWith = undefined;
  }
  getClientRects() {
    return this.hidden ? [] : [{}];
  }
  getBoundingClientRect() {
    return { top: this.rectTop };
  }
  hasAttribute(attr) {
    return attr === "data-row" && "id" in this.dataset;
  }
  focus(opts) {
    doc.activeElement = this;
    this.focusedWith = opts;
  }
  closest(sel) {
    return this.within && sel.includes(this.within) ? this : null;
  }
}

export class List extends El {
  constructor(rows, { top = 0, scrollTop = 0 } = {}) {
    super("list");
    this.rows = rows;
    this.rectTop = top;
    this.scrollTop = scrollTop;
  }
  querySelectorAll() {
    return this.rows;
  }
  contains(el) {
    return el === this || this.rows.includes(el);
  }
}

export const doc = {
  activeElement: null,
  open: false,
  querySelector: () => (doc.open ? {} : null),
};

export function install() {
  globalThis.HTMLElement = El;
  globalThis.document = doc;
  globalThis.window = {};
}
