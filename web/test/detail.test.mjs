import assert from "node:assert/strict";
import { after, before, describe, test } from "node:test";
import { createServer } from "vite";

const ask = (n, extra = {}) => ({
  card_id: `c${n}`,
  ask: n,
  question: `q${n}`,
  asker: "mgr",
  ...extra,
});
const base = {
  id: "p-1",
  title: "T",
  depot: "dep",
  stage: "decide",
  status: "open",
  state: "wait",
  revision: "abcdef123",
  asks: [],
  stops: [],
  moves: [],
  eta: "12m",
};

describe("parcel detail frame", () => {
  let vite;
  let render;
  let Detail;
  let noteInActions;

  before(async () => {
    globalThis.window ??= {};
    globalThis.window.location ??= { pathname: "/mini", search: "" };
    globalThis.document ??= { hidden: false };
    vite = await createServer({
      root: new URL("..", import.meta.url).pathname,
      logLevel: "silent",
      server: { middlewareMode: true, hmr: false },
    });
    ({ render } = await vite.ssrLoadModule("svelte/server"));
    ({ noteInActions } = await vite.ssrLoadModule("/src/api.ts"));
    Detail = (await vite.ssrLoadModule("/src/ParcelDetail.svelte")).default;
  });

  after(async () => {
    await vite?.close();
  });

  const html = (detail) => {
    const noop = () => {};
    return render(Detail, {
      props: {
        detail: { ...base, ...detail },
        tr: (k, v) => (v ? `${k}${JSON.stringify(v)}` : k),
        reduceMotion: true,
        onToggle: noop,
        loadMedia: noop,
        loadScreen: noop,
        interruptSession: noop,
        now: 0,
        lang: "en",
        writeBead: noop,
        addNote: noop,
        toggleHold: noop,
        cancelBead: noop,
        writing: false,
        openAsk: noop,
        openingAsk: false,
        openDetail: noop,
        mediaIndex: undefined,
        mediaCompare: undefined,
      },
    }).body;
  };

  test("head shows stage and ETA; empty regions are not rendered", () => {
    const out = html({});
    assert.match(out, /mini\.eta\{"value":"12m"\}/);
    assert.match(out, /detail-stage[^>]*>decide</);
    assert.doesNotMatch(
      out,
      /timeline-region|evidence-region|class="flow"|mini\.note_btn/,
    );
    assert.match(html({ eta: "", late: "late 5m" }), /late 5m/);
  });

  test("note joins Hold/More only while an ask is open; asks are numbered when several", () => {
    assert.equal(noteInActions({ ...base, asks: [ask(1)] }), true);
    assert.equal(
      noteInActions({ ...base, asks: [ask(1)], status: "closed" }),
      false,
    );
    assert.equal(
      noteInActions({ ...base, asks: [ask(1, { default_at: "x" })] }),
      false,
    );
    assert.match(html({ asks: [ask(1)] }), /mini\.note_btn/);
    assert.doesNotMatch(html({}), /mini\.note_btn/);
    const two = html({ asks: [ask(1), ask(2)] });
    assert.match(two, /mini\.open_ask_num\{"n":1\}/);
    assert.match(two, /mini\.open_ask_num\{"n":2\}/);
    assert.doesNotMatch(html({ asks: [ask(1)] }), /open_ask_num|ask-open-btn/);
  });

  test("timeline and evidence regions mount once when present", () => {
    const out = html({
      stops: [{ stage: "plan", attempt: 1, status: "done" }],
      diff_stat: "1 file",
    });
    assert.equal(out.match(/timeline-region/g).length, 1);
    assert.equal(out.match(/class="[^"]*evidence-region/g).length, 1);
  });
});
