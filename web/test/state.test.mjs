import assert from "node:assert/strict";
import { after, before, describe, test } from "node:test";
import { createServer } from "vite";

describe("mini back stack and toasts", () => {
  let vite;
  let state;

  before(async () => {
    globalThis.window ??= {};
    globalThis.window.location ??= { pathname: "/mini", search: "" };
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

  test("goBack unwinds compare, note sheet, viewer, then detail", () => {
    const s = new state.MiniState();
    s.detailID = "yt-1";
    s.mediaIndex = 2;
    s.mediaNoteOpen = true;
    s.mediaCompare = [0, 1];
    s.goBack();
    assert.equal(s.mediaCompare, undefined);
    assert.equal(s.mediaNoteOpen, true);
    assert.equal(s.mediaIndex, 2);
    s.goBack();
    assert.equal(s.mediaNoteOpen, false);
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

  function forbiddenFetch(calls) {
    return async () => {
      calls.count++;
      return new Response(JSON.stringify({ error: "forbidden" }), {
        status: 403,
        headers: { "Content-Type": "application/json" },
      });
    };
  }

  test("a 403 write surfaces the expired banner without replaying the POST", async () => {
    const calls = { count: 0 };
    globalThis.fetch = forbiddenFetch(calls);
    const s = new state.MiniState();
    s.detailID = "b1";
    s.detail = { id: "b1", revision: "r1" };
    await s.writeBead({ kind: "advance", label: "Go", to: "next" }, "", "r1");
    assert.equal(s.detailIssue, "expired");
    assert.equal(s.issue, "expired");
    assert.equal(s.writing, false);
    assert.equal(calls.count, 1);
  });

  test("a 403 open-ask surfaces the expired banner without replaying the POST", async () => {
    const calls = { count: 0 };
    globalThis.fetch = forbiddenFetch(calls);
    const s = new state.MiniState();
    s.detailID = "b1";
    s.detail = { id: "b1", revision: "r1" };
    await s.openAsk("c1");
    assert.equal(s.detailIssue, "expired");
    assert.equal(s.issue, "expired");
    assert.equal(s.openingAsk, false);
    assert.equal(calls.count, 1);
  });

  test("goBack keeps LinesView backlog folds", () => {
    const s = new state.MiniState();
    assert.deepEqual(s.linesBacklog, {});
    s.linesBacklog = { depot: true };
    s.detailID = "b1";
    s.detail = { id: "b1", revision: "r1" };
    s.goBack();
    assert.equal(s.detailID, "");
    assert.deepEqual(s.linesBacklog, { depot: true });
  });

  test("openDetail pushes parent onto back-stack and goBack unwinds to parent then list", async () => {
    globalThis.fetch = async (url) => {
      const id = decodeURIComponent(String(url).split("/").pop() ?? "");
      return new Response(
        JSON.stringify({ id, title: id, state: "idle", asks: [], stops: [] }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    };
    const s = new state.MiniState();
    await s.openDetail("epic-1");
    assert.equal(s.detailID, "epic-1");
    assert.deepEqual(s.detailStack, []);
    await s.openDetail("child-1");
    assert.equal(s.detailID, "child-1");
    assert.deepEqual(s.detailStack, ["epic-1"]);
    assert.equal(s.backLabel, "epic-1");
    s.goBack();
    await new Promise((resolve) => setTimeout(resolve, 10));
    assert.equal(s.detailID, "epic-1");
    assert.deepEqual(s.detailStack, []);
    s.goBack();
    assert.equal(s.detailID, "");
    assert.equal(s.detail, undefined);
  });
});
