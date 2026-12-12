import assert from "node:assert/strict";
import { after, before, describe, test } from "node:test";
import { createServer } from "vite";

describe("mini back stack and toasts", () => {
  let vite;
  let state;

  before(async () => {
    globalThis.window ??= {};
    vite = await createServer({
      root: new URL("..", import.meta.url).pathname,
      logLevel: "silent",
      server: { middlewareMode: true, hmr: false },
    });
    state = await vite.ssrLoadModule("/src/state.svelte.ts");
  });

  after(async () => {
    await vite?.close();
  });

  test("goBack unwinds compare, viewer, then detail", () => {
    const s = new state.MiniState();
    s.detailID = "yt-1";
    s.mediaIndex = 2;
    s.mediaCompare = [0, 1];
    s.goBack();
    assert.equal(s.mediaCompare, undefined);
    assert.equal(s.mediaIndex, 2);
    assert.equal(s.detailID, "yt-1");
    s.goBack();
    assert.equal(s.mediaIndex, undefined);
    assert.equal(s.detailID, "yt-1");
    s.goBack();
    assert.equal(s.detailID, "");
    assert.equal(s.detail, undefined);
  });

  test("a plain toast does not steal an action toast", async () => {
    const s = new state.MiniState();
    let undone = false;
    s.showToast(
      "held",
      {
        label: "Undo",
        run: () => {
          undone = true;
        },
      },
      30,
    );
    s.showToast("note added");
    assert.equal(s.toast, "held");
    assert.ok(s.toastAction);
    s.runToastAction();
    assert.equal(undone, true);
    assert.equal(s.toastAction, undefined);
    s.showToast("note added", undefined, 20);
    assert.equal(s.toast, "note added");
    await new Promise((resolve) => setTimeout(resolve, 50));
    assert.equal(s.toast, "");
  });
});
