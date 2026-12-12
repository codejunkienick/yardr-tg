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

function sseResponse(signal, onStart) {
  const stream = new ReadableStream({
    start(controller) {
      onStart?.(controller);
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

function createMiniFetch({
  asks = () => 0,
  detailAsks = () => 0,
  onHome,
  onDetail,
  onEvents = (init) => sseResponse(init.signal),
} = {}) {
  return async (url, init = {}) => {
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
      onHome?.();
      const count = asks();
      return jsonResponse({
        yard: "test",
        counts: {
          in_transit: 1,
          moving: 0,
          your_turn: count,
          held: 0,
          blocking_asks: count,
        },
        parcels: [],
      });
    }
    if (path.endsWith("/beads/b1")) {
      onDetail?.();
      return jsonResponse({
        id: "b1",
        title: "Bead 1",
        state: "run",
        asks: Array.from({ length: detailAsks() }, (_, i) => ({
          card_id: `c${i + 1}`,
          ask: i + 1,
        })),
        stops: [],
      });
    }
    if (path.endsWith("/events")) {
      return onEvents(init);
    }
    throw new Error(`unexpected request: ${path}`);
  };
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

    globalThis.fetch = createMiniFetch({
      asks: () => asks,
      detailAsks: () => detailAsks,
      onHome: () => {
        homeCalls++;
      },
      onDetail: () => {
        detailCalls++;
      },
      onEvents: async (init) => {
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
      },
    });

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

    globalThis.fetch = createMiniFetch({
      asks: () => asks,
      onEvents: () => {
        eventCalls++;
        return jsonResponse({ error: "events unavailable" }, 503);
      },
    });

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

  test("retains toast undo while writing and runs once write finishes", () => {
    const state = new MiniState();
    let ran = 0;
    state.showToast(
      "Held",
      {
        label: "Undo",
        run: () => {
          ran++;
        },
      },
      5_000,
    );
    state.writing = true;
    state.runToastAction();
    assert.equal(ran, 0);
    assert.equal(state.toast, "Held");
    assert.equal(state.toastAction?.label, "Undo");

    state.writing = false;
    state.runToastAction();
    assert.equal(ran, 1);
    assert.equal(state.toast, "");
    assert.equal(state.toastAction, undefined);
  });

  test("retains home staleness across detail open during debounce and bounds burst wait", async () => {
    globalThis.document.hidden = false;
    let homeCalls = 0;
    let sseController;

    globalThis.fetch = createMiniFetch({
      onHome: () => {
        homeCalls++;
      },
      onEvents: (init) =>
        sseResponse(init.signal, (controller) => {
          sseController = controller;
        }),
    });

    const state = new MiniState();
    const stop = state.run();
    try {
      await waitFor(() => homeCalls === 2 && Boolean(sseController));

      // Event schedules home debounce, then user enters detail before 350ms elapses.
      sseController.enqueue(
        encoder.encode('data: {"seq":1,"kind":"bead_updated","bead":"b1"}\n\n'),
      );
      await sleep(50);
      await state.openDetail("b1");
      await sleep(400);
      assert.equal(homeCalls, 2);

      // Returning home must still refresh because home staleness was retained.
      state.goBack();
      await waitFor(() => homeCalls === 3);

      // Sustained burst every 150ms must still flush within max-wait (1500ms).
      let seq = 2;
      const burst = setInterval(() => {
        sseController.enqueue(
          encoder.encode(
            `data: {"seq":${seq++},"kind":"bead_updated","bead":"b2"}\n\n`,
          ),
        );
      }, 150);
      try {
        await waitFor(() => homeCalls >= 4, 2_200);
      } finally {
        clearInterval(burst);
      }
    } finally {
      stop();
    }
  });

  test("refreshes open epic detail when a displayed child bead moves", async () => {
    globalThis.document.hidden = false;
    let detailCalls = 0;
    let childStage = "new";
    let sseController;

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
        return jsonResponse({
          yard: "test",
          counts: {
            in_transit: 1,
            moving: 0,
            your_turn: 0,
            held: 0,
            blocking_asks: 0,
          },
          parcels: [],
        });
      }
      if (path.endsWith("/beads/epic-1")) {
        detailCalls++;
        return jsonResponse({
          id: "epic-1",
          title: "Epic 1",
          state: "run",
          asks: [],
          stops: [],
          children: [
            {
              id: "child-1",
              title: "Child 1",
              stage: childStage,
              status: "open",
              state: "run",
            },
          ],
          child_summary: { done_count: 0, total_count: 1 },
        });
      }
      if (path.endsWith("/events")) {
        return sseResponse(init.signal, (controller) => {
          sseController = controller;
        });
      }
      throw new Error(`unexpected request: ${path}`);
    };

    const state = new MiniState();
    const stop = state.run();
    try {
      await state.openDetail("epic-1");
      await waitFor(() => Boolean(sseController));
      // Absorb any launch catch-up refresh before taking the baseline.
      await sleep(600);
      assert.equal(state.detail?.children?.[0]?.stage, "new");
      const baseline = detailCalls;

      // An unrelated bead's move must not refresh the open epic.
      sseController.enqueue(
        encoder.encode(
          'data: {"seq":1,"kind":"bead_moved","bead":"other-9"}\n\n',
        ),
      );
      await sleep(500);
      assert.equal(detailCalls, baseline);

      // A displayed child's move refreshes the epic (stage and done count).
      childStage = "review";
      sseController.enqueue(
        encoder.encode(
          'data: {"seq":2,"kind":"bead_moved","bead":"child-1"}\n\n',
        ),
      );
      await waitFor(() => detailCalls > baseline);
      await waitFor(() => state.detail?.children?.[0]?.stage === "review");
    } finally {
      stop();
    }
  });
});
