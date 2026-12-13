import assert from "node:assert/strict";
import { after, before, describe, test } from "node:test";
import { createServer } from "vite";

describe("StatusDot", () => {
  let vite;
  let render;
  let StatusDot;
  before(async () => {
    vite = await createServer({
      root: new URL("..", import.meta.url).pathname,
      logLevel: "silent",
      server: { middlewareMode: true, hmr: false },
    });
    ({ render } = await vite.ssrLoadModule("svelte/server"));
    ({ default: StatusDot } = await vite.ssrLoadModule(
      "/src/StatusDot.svelte",
    ));
  });
  after(() => vite?.close());

  const show = (tone) =>
    render(StatusDot, { props: { tone, tr: (k) => k } }).body;

  test("closed beads keep a distinct closed label, not idle", () => {
    const body = show("closed");
    assert.match(body, /class="dot closed/);
    assert.ok(body.includes("●"));
    assert.ok(body.includes("mini.status_closed"));
    assert.doesNotMatch(body, /mini\.status_idle/);
  });

  test("known tones map to glyph and key; unknown falls back to idle", () => {
    for (const [tone, glyph, key] of [
      ["run", "▶", "mini.status_running"],
      ["wait", "◆", "mini.needs_answer"],
      ["fault", "■", "mini.status_held"],
      ["idle", "○", "mini.status_idle"],
    ]) {
      const body = show(tone);
      assert.match(body, new RegExp(`class="dot ${tone}`));
      assert.ok(body.includes(glyph), `${tone} glyph`);
      assert.ok(body.includes(key), `${tone} key`);
    }
    for (const tone of [undefined, "", "bogus", "CLOSED"]) {
      const body = show(tone);
      assert.match(body, /class="dot idle/);
      assert.ok(body.includes("○"));
      assert.ok(body.includes("mini.status_idle"));
    }
  });

  test("without tr the dot is a presentational glyph", () => {
    const { body } = render(StatusDot, { props: { tone: "run" } });
    assert.match(body, /role="presentation"/);
    assert.doesNotMatch(body, /class="word"/);
  });
});
