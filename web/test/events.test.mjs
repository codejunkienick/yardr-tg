import assert from "node:assert/strict";
import { after, before, describe, test } from "node:test";
import { createServer } from "vite";

const encoder = new TextEncoder();
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

const listeners = new Map();
globalThis.window = {
  location: { pathname: "/mini", search: "" },
  Telegram: { WebApp: { initData: "user=1&hash=ok" } },
};
globalThis.document = {
  hidden: false,
  documentElement: { lang: "en" },
  title: "",
  addEventListener(type, fn) {
    if (!listeners.has(type)) listeners.set(type, new Set());
    listeners.get(type).add(fn);
  },
  removeEventListener(type, fn) {
    listeners.get(type)?.delete(fn);
  },
};

function setHidden(hidden) {
  globalThis.document.hidden = hidden;
  for (const fn of listeners.get("visibilitychange") ?? []) fn();
}

function jsonResponse(body, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function sseResponse(signal) {
  const stream = new ReadableStream({
    start(controller) {
      controller.enqueue(encoder.encode(": ok\n\n"));
      signal?.addEventListener(
        "abort",
        () => {
          try {
            controller.close();
          } catch {}
        },
        { once: true },
      );
    },
  });
  return new Response(stream, {
    status: 200,
    headers: { "Content-Type": "text/event-stream; charset=utf-8" },
  });
}

async function waitFor(predicate, timeoutMs = 1_500) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (predicate()) return;
    await sleep(25);
  }
  assert.fail("timed out waiting for expected MiniState update");
}

describe("MiniState SSE catch-up", () => {
  let vite;
  let MiniState;

  before(async () => {
    vite = await createServer({
      server: { middlewareMode: true },
      appType: "custom",
      logLevel: "silent",
    });
    ({ MiniState } = await vite.ssrLoadModule("/src/state.svelte.ts"));
  });

  after(async () => {
    await vite?.close();
  });

  test("refreshes active view once after SSE registration on launch and visibility resume", async () => {
    globalThis.document.hidden = false;
    let asks = 0;
    let detailAsks = 0;
    let homeCalls = 0;
    let detailCalls = 0;
    let eventCalls = 0;

    globalThis.fetch = async (url, init = {}) => {
      const path = String(url);
      if (path.endsWith("/bootstrap")) {
        return jsonResponse({
          ok: true,
          lang: "en",
          strings: {},
          yard: "test",
          bot_username: "",
        });
      }
      if (path.endsWith("/home")) {
        homeCalls++;
        return jsonResponse({
          yard: "test",
          counts: {
            in_transit: 1,
            moving: 0,
            your_turn: asks,
            held: 0,
            blocking_asks: asks,
          },
          parcels: [],
        });
      }
      if (path.endsWith("/beads/b1")) {
        detailCalls++;
        return jsonResponse({
          id: "b1",
          title: "Bead 1",
          state: "run",
          asks: Array.from({ length: detailAsks }, (_, i) => ({
            card_id: `c${i + 1}`,
            ask: i + 1,
          })),
          stops: [],
        });
      }
      if (path.endsWith("/events")) {
        eventCalls++;
        // Ask arrives after snapshot read but before SSE registration completes.
        if (eventCalls === 1) {
          setTimeout(() => {
            asks = 1;
          }, 40);
          await sleep(100);
        } else if (eventCalls === 2) {
          setTimeout(() => {
            asks = 2;
          }, 40);
          await sleep(100);
        } else if (eventCalls === 3) {
          setTimeout(() => {
            detailAsks = 1;
          }, 40);
          await sleep(100);
        }
        if (init.signal?.aborted) throw new Error("aborted");
        return sseResponse(init.signal);
      }
      throw new Error(`unexpected request: ${path}`);
    };

    const state = new MiniState();
    const stop = state.run();
    try {
      await waitFor(() => state.home?.counts?.your_turn === 1);
      assert.equal(eventCalls, 1);
      assert.equal(homeCalls, 2);

      setHidden(true);
      await sleep(30);
      setHidden(false);

      await waitFor(() => state.home?.counts?.your_turn === 2);
      assert.equal(eventCalls, 2);
      assert.equal(homeCalls, 4);

      await state.openDetail("b1");
      assert.equal(state.detail?.asks?.length, 0);
      setHidden(true);
      await sleep(30);
      setHidden(false);

      await waitFor(() => state.detail?.asks?.length === 1);
      assert.equal(eventCalls, 3);
      assert.equal(detailCalls, 3);
    } finally {
      stop();
    }
  });

  test("preserves initial launch and visibility resume loads when /events is unavailable", async () => {
    globalThis.document.hidden = false;
    let asks = 1;
    let eventCalls = 0;

    globalThis.fetch = async (url) => {
      const path = String(url);
      if (path.endsWith("/bootstrap")) {
        return jsonResponse({
          ok: true,
          lang: "en",
          strings: {},
          yard: "test",
          bot_username: "",
        });
      }
      if (path.endsWith("/home")) {
        return jsonResponse({
          yard: "test",
          counts: {
            in_transit: 1,
            moving: 0,
            your_turn: asks,
            held: 0,
            blocking_asks: asks,
          },
          parcels: [],
        });
      }
      if (path.endsWith("/events")) {
        eventCalls++;
        return jsonResponse({ error: "events unavailable" }, 503);
      }
      throw new Error(`unexpected request: ${path}`);
    };

    const state = new MiniState();
    const stop = state.run();
    try {
      await waitFor(
        () => state.home?.counts?.your_turn === 1 && eventCalls === 1,
      );
      assert.equal(state.homeIssue, undefined);

      asks = 3;
      setHidden(true);
      await sleep(30);
      setHidden(false);

      await waitFor(
        () => state.home?.counts?.your_turn === 3 && eventCalls === 2,
      );
      assert.equal(state.homeIssue, undefined);
    } finally {
      stop();
    }
  });
});
