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
  inbox = () => ({ items: [], unavailable: [], limited: [] }),
  onHome,
  onDetail,
  onInbox,
  crew,
  timers,
  crewScreen,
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
    if (/\/inbox(\?|$)/.test(path)) {
      onInbox?.();
      const body = await inbox(init);
      if (body instanceof Response) return body;
      return jsonResponse(body);
    }
    if (path.endsWith("/events")) {
      return onEvents(init);
    }
    if (crew && path.endsWith("/crew")) {
      return crew(init);
    }
    if (timers && path.endsWith("/timers")) {
      return timers(init);
    }
    const screen = path.match(/\/crew\/([^/]+)\/screen$/);
    if (crewScreen && screen) {
      return crewScreen(decodeURIComponent(screen[1]), init);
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

  test("a deep link opens only its root and a direct Inbox exit cancels the read and refreshes stale home", async () => {
    const app = window.Telegram.WebApp;
    app.initDataUnsafe = { start_param: "bead_b1" };
    let homes = 0,
      signal;
    globalThis.fetch = createMiniFetch({
      onHome: () => homes++,
      inbox: (init) =>
        new Promise((resolve) => {
          signal = init.signal;
          signal.addEventListener("abort", () =>
            resolve({ items: [], limited: [], unavailable: [] }),
          );
        }),
    });
    const state = new MiniState();
    const stop = state.run();
    try {
      await waitFor(() => state.detail?.id === "b1");
      assert.equal(state.parcelSelectedID, "b1");
      assert.deepEqual(state.detailStack, []);
      state.inboxScope = "crew";
      const opening = state.openInbox();
      assert.equal(state.destination, "inbox");
      assert.equal(state.detailID, "");
      state.selectTab("lines");
      await opening;
      assert.ok(signal.aborted);
      assert.equal(state.inbox, undefined);
      assert.equal(state.inboxLoading, false);
      assert.equal(state.destination, "lines");
      assert.equal(state.returnFocusInboxBtn, false);
      assert.equal(state.inboxScope, "crew");
      assert.equal(homes, 2);
      state.openInbox();
      state.goBack();
      assert.equal(state.destination, "parcels");
      assert.equal(state.returnFocusInboxBtn, true);
    } finally {
      stop();
      delete app.initDataUnsafe;
    }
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

  test("worker interrupt is bound to the shown live parcel and never retries after refusal", async () => {
    const state = new MiniState();
    const calls = [];
    globalThis.fetch = async (path, init) => {
      calls.push([
        path,
        init.method,
        init.headers.get("X-Telegram-Init-Data") === state.initData,
      ]);
      if (calls.length === 1) return jsonResponse({ ok: true });
      return jsonResponse({}, calls.length === 2 ? 200 : 403);
    };
    state.detailID = "b1";
    state.detail = { id: "b1", working: true };
    const { interruptSession } = state.actionsFor("b1");
    await assert.rejects(interruptSession("b2"));
    await interruptSession("b1");
    await assert.rejects(interruptSession("b1")); // Missing acknowledgement.
    state.detail.working = false;
    await assert.rejects(interruptSession("b1"));
    state.detail.working = true;
    await assert.rejects(interruptSession("b1"));
    assert.equal(state.issue, "expired");
    await assert.rejects(interruptSession("b1"));
    const write = ["/mini/api/beads/b1/interrupt", "POST", true];
    assert.deepEqual(calls, [write, write, write]);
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

  test("the reader owns ticks after A to B; the queue refreshes once on return", async () => {
    globalThis.document.hidden = false;
    let homeCalls = 0;
    const detailCalls = { b1: 0, b2: 0 };
    let sse;
    const base = createMiniFetch({
      onHome: () => homeCalls++,
      onDetail: () => detailCalls.b1++,
      onEvents: (init) => sseResponse(init.signal, (c) => (sse = c)),
    });
    globalThis.fetch = async (url, init) => {
      if (!String(url).endsWith("/beads/b2")) return base(url, init);
      detailCalls.b2++;
      return jsonResponse({ id: "b2", title: "B2", asks: [], stops: [] });
    };
    const tickFor = (seq, bead) =>
      sse.enqueue(
        encoder.encode(
          `data: {"seq":${seq},"kind":"bead_moved","bead":"${bead}"}\n\n`,
        ),
      );
    const state = new MiniState();
    const stop = state.run();
    try {
      await waitFor(() => homeCalls === 2 && Boolean(sse));
      await state.selectParcel("b1");
      await state.selectParcel("b2");
      await sleep(450);
      const before = { ...detailCalls };
      tickFor(1, "b1");
      await sleep(500);
      assert.deepEqual(detailCalls, before, "A's move leaves B alone");
      tickFor(2, "b2");
      await waitFor(() => detailCalls.b2 === before.b2 + 1);
      assert.equal(homeCalls, 2, "the queue snapshot is retained");
      state.goBack();
      await waitFor(() => homeCalls === 3);
      await sleep(450);
      assert.equal(homeCalls, 3);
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

  test("active Inbox invalidates on mail/hook/read/ask/subscription ticks, revalidates on resume, and keeps stale rows offline", async () => {
    globalThis.document.hidden = false;
    let homeCalls = 0;
    let inboxCalls = 0;
    let inboxOffline = false;
    let rev = 1;
    let sseController;

    globalThis.fetch = createMiniFetch({
      onHome: () => {
        homeCalls++;
      },
      onInbox: () => {
        inboxCalls++;
      },
      inbox: () => {
        if (inboxOffline) return jsonResponse({ error: "unavailable" }, 503);
        return {
          items: [
            {
              key: `mail:${rev}`,
              kind: "mail",
              origin: "internal",
              at: "2026-12-12T10:10:00Z",
              sender: "yor",
              excerpt: `rev ${rev}`,
            },
          ],
          unavailable: [],
          limited: [],
        };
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
      // Launch must not fetch /api/inbox while on Parcels.
      assert.equal(inboxCalls, 0);

      await state.openInbox();
      assert.equal(inboxCalls, 1);
      assert.equal(state.inbox?.items?.[0]?.key, "mail:1");
      const homeBeforeInbox = homeCalls;

      // Coalesced mail, hook, mail_read, notifications_read, ask, subscribed ticks refresh active Inbox without touching home.
      rev = 2;
      for (const [seq, kind] of [
        [10, "mail"],
        [11, "hook"],
        [12, "mail_read"],
        [13, "notifications_read"],
        [14, "ask"],
        [15, "subscribed"],
      ]) {
        sseController.enqueue(
          encoder.encode(`data: {"seq":${seq},"kind":"${kind}"}\n\n`),
        );
      }
      await waitFor(() => state.inbox?.items?.[0]?.key === "mail:2");
      assert.equal(inboxCalls, 2);
      assert.equal(homeCalls, homeBeforeInbox);

      // Hidden tab skips reads; resume revalidates Inbox only.
      rev = 3;
      setHidden(true);
      await sleep(30);
      assert.equal(inboxCalls, 2);
      setHidden(false);
      await waitFor(() => state.inbox?.items?.[0]?.key === "mail:3");
      assert.equal(homeCalls, homeBeforeInbox);

      // Offline refresh failure retains same-session stale rows.
      inboxOffline = true;
      await state.loadInbox();
      assert.equal(state.inboxIssue, "offline");
      assert.equal(state.inbox?.items?.[0]?.key, "mail:3");
    } finally {
      stop();
    }
  });

  test("a delayed reply tick refreshes the open Crew topic once and keeps it selected; Mine starts clear", async () => {
    globalThis.document.hidden = false;
    const urls = [];
    let n = 1;
    let sseController;
    const msg = (i) => ({
      seq: String(40 + i),
      at: `2026-12-12T10:0${i}:00Z`,
      from_a: i === 0,
      origin: "internal",
      excerpt: `m${i}`,
    });
    globalThis.fetch = createMiniFetch({
      inbox: () => ({
        items: [
          {
            key: "topic:cc",
            kind: "topic",
            origin: "internal",
            at: "2026-12-12T10:00:00Z",
            topic: {
              a: "secretary",
              b: "yardmaster",
              count: n,
              messages: Array.from({ length: n }, (_, i) => msg(i)),
            },
          },
        ],
        unavailable: [],
        limited: [],
      }),
      onEvents: (init) =>
        sseResponse(init.signal, (c) => {
          sseController = c;
        }),
    });
    const origFetch = globalThis.fetch;
    globalThis.fetch = (url, init) => {
      urls.push(String(url));
      return origFetch(url, init);
    };
    const state = new MiniState();
    const stop = state.run();
    try {
      await waitFor(() => Boolean(sseController));
      state.selectInboxScope("crew");
      await state.openInbox();
      state.selectInboxItem("topic:cc");
      const crew = () =>
        urls.filter((u) => u.endsWith("/inbox?scope=crew")).length;
      const before = crew();
      n = 2;
      sseController.enqueue(
        encoder.encode('data: {"seq":41,"kind":"mail"}\n\n'),
      );
      await waitFor(
        () => state.inboxSelectedItem?.topic?.messages.length === 2,
      );
      assert.equal(crew(), before + 1);
      assert.equal(urls.filter((u) => u.endsWith("/events")).length, 1);
      assert.equal(state.inboxSelectedKey, "topic:cc");
      state.selectInboxScope("mine");
      assert.equal(state.inboxSelectedKey, "");
      await waitFor(() => urls.at(-1).endsWith("/inbox?scope=mine"));
    } finally {
      stop();
    }
  });

  test("sustained SSE ticks do not starve a slow partial Inbox read and coalesce into one follow-up", async () => {
    globalThis.document.hidden = false;
    let inboxStarts = 0;
    let inboxAborts = 0;
    let sseController;

    globalThis.fetch = createMiniFetch({
      onInbox: () => {
        inboxStarts++;
      },
      inbox: (init) => {
        const call = inboxStarts;
        return new Promise((resolve, reject) => {
          const timer = setTimeout(() => {
            resolve({
              items: [
                {
                  key: `mail:partial-${call}`,
                  kind: "mail",
                  origin: "internal",
                  at: "2026-12-12T10:10:00Z",
                  sender: "yor",
                  excerpt: `partial ${call}`,
                },
              ],
              unavailable: ["mail"],
              limited: [],
            });
          }, 900);
          init?.signal?.addEventListener("abort", () => {
            clearTimeout(timer);
            inboxAborts++;
            reject(new DOMException("aborted", "AbortError"));
          });
        });
      },
      onEvents: (init) =>
        sseResponse(init.signal, (controller) => {
          sseController = controller;
        }),
    });

    const state = new MiniState();
    const stop = state.run();
    try {
      await waitFor(() => Boolean(sseController));
      const opening = state.openInbox();
      // Emit sustained noted ticks faster than the slow partial response.
      let seq = 100;
      const ticks = setInterval(() => {
        sseController.enqueue(
          encoder.encode(`data: {"seq":${seq++},"kind":"noted"}\n\n`),
        );
      }, 200);
      try {
        await opening;
        assert.equal(inboxAborts, 0);
        assert.equal(state.inbox?.items?.[0]?.key, "mail:partial-1");
        assert.deepEqual(state.inbox?.unavailable, ["mail"]);
      } finally {
        clearInterval(ticks);
      }
      // Intervening ticks coalesce into one follow-up read that also completes.
      await waitFor(
        () => state.inbox?.items?.[0]?.key === "mail:partial-2",
        2_500,
      );
      assert.equal(inboxStarts, 2);
      assert.equal(inboxAborts, 0);

      // Leaving Inbox still aborts an obsolete in-flight read.
      void state.loadInbox();
      await waitFor(() => inboxStarts === 3);
      state.goBack();
      assert.equal(inboxAborts, 1);
    } finally {
      stop();
    }
  });

  test("hook, hook_rejected, and hook_blocked coalesce in active Inbox with zero hidden fetches off-tab", async () => {
    globalThis.document.hidden = false;
    let homeCalls = 0;
    let inboxCalls = 0;
    let rev = 1;
    let sseController;

    globalThis.fetch = createMiniFetch({
      onHome: () => {
        homeCalls++;
      },
      onInbox: () => {
        inboxCalls++;
      },
      inbox: () => ({
        items: [
          {
            key: "hook-thread:abc123",
            kind: "hook",
            origin: "external",
            at: "2026-12-12T10:25:00Z",
            source: "forgejo",
            title: `PR #184 rev ${rev}`,
            thread: { title: `PR #184 rev ${rev}`, count: rev },
            deliveries: [
              {
                key: `notice:${rev}`,
                at: "2026-12-12T10:25:00Z",
                kind: "pull_request_review",
                author: "Mira",
                state: "changes_requested",
                excerpt: `rev ${rev}`,
              },
            ],
            receiver_key: "hook-rx:forgejo1",
          },
        ],
        sources: [
          {
            key: "hook-rx:forgejo1",
            source: "forgejo",
            status: rev === 1 ? "accepted" : "refused",
            accepted_at: "2026-12-12T10:20:00Z",
            refused_at: rev === 1 ? undefined : "2026-12-12T10:26:00Z",
          },
        ],
        unavailable: [],
        limited: [],
      }),
      onEvents: (init) =>
        sseResponse(init.signal, (controller) => {
          sseController = controller;
        }),
    });

    const state = new MiniState();
    const stop = state.run();
    try {
      await waitFor(() => homeCalls === 2 && Boolean(sseController));
      const baselineHome = homeCalls;

      // Off-tab (Parcels): hook, hook_rejected, hook_blocked trigger neither /inbox nor /home.
      for (const [seq, kind] of [
        [200, "hook"],
        [201, "hook_rejected"],
        [202, "hook_blocked"],
      ]) {
        sseController.enqueue(
          encoder.encode(`data: {"seq":${seq},"kind":"${kind}"}\n\n`),
        );
      }
      await sleep(450);
      assert.equal(inboxCalls, 0);
      assert.equal(homeCalls, baselineHome);

      // Active Inbox: hook_rejected + hook_blocked + notification coalesce into one /inbox refresh.
      await state.openInbox();
      assert.equal(inboxCalls, 1);
      assert.equal(state.inbox?.sources?.[0]?.status, "accepted");

      rev = 2;
      for (const [seq, kind] of [
        [203, "hook"],
        [204, "hook_rejected"],
        [205, "hook_blocked"],
        [206, "notification"],
      ]) {
        sseController.enqueue(
          encoder.encode(`data: {"seq":${seq},"kind":"${kind}"}\n\n`),
        );
      }
      await waitFor(() => state.inbox?.sources?.[0]?.status === "refused");
      assert.equal(inboxCalls, 2);
      assert.equal(homeCalls, baselineHome);

      // Hidden tab does not fetch even when hook_rejected arrives.
      rev = 3;
      setHidden(true);
      await sleep(30);
      assert.equal(inboxCalls, 2);
      setHidden(false);
      await waitFor(() => state.inbox?.items?.[0]?.thread?.count === 3);
      assert.equal(homeCalls, baselineHome);
    } finally {
      stop();
    }
  });
  test("signed launch → Lines → Crew → status change → Back: one paired GET per entry, coalesced crew ticks, no Home wake, no POSTs", async () => {
    globalThis.document.hidden = false;
    let homeCalls = 0;
    let crewCalls = 0;
    let status = "working";
    let sse;
    const requests = [];
    const inner = createMiniFetch({
      onHome: () => homeCalls++,
      timers: () => jsonResponse({ items: [], limited: false, partial: false }),
      crew: (init) => {
        crewCalls++;
        assert.equal(
          new Headers(init.headers).get("X-Telegram-Init-Data"),
          "user=1&hash=ok",
        );
        return jsonResponse({
          members: [
            {
              name: "yardmaster",
              enabled: true,
              state: "running",
              status,
              line_key: "k1",
            },
          ],
          limited: false,
          partial: false,
        });
      },
      onEvents: (init) =>
        sseResponse(init.signal, (c) => {
          sse = c;
        }),
    });
    globalThis.fetch = (url, init = {}) => {
      requests.push(
        `${init.method ?? "GET"} ${String(url).replace(/^.*\/api/, "")}`,
      );
      return inner(url, init);
    };
    const tick = (seq, kind) =>
      sse.enqueue(encoder.encode(`data: {"seq":${seq},"kind":"${kind}"}\n\n`));
    const state = new MiniState();
    const stop = state.run();
    try {
      await waitFor(() => Boolean(state.home && sse));
      await sleep(600);
      tick(1, "crew_status");
      await sleep(450);
      assert.equal(crewCalls, 0, "no hidden roster read");
      state.selectTab("lines");
      state.selectLinesSection("crew");
      await waitFor(() => state.crew.roster?.members[0]?.status === "working");
      assert.equal(crewCalls, 1);
      const homeBaseline = homeCalls;
      status = "blocked";
      tick(2, "crew_status");
      tick(3, "crew_usage");
      tick(4, "crew_launch_failed");
      await waitFor(() => state.crew.roster?.members[0]?.status === "blocked");
      await sleep(450);
      assert.equal(crewCalls, 2, "burst coalesced into one read");
      assert.equal(homeCalls, homeBaseline, "crew chatter never wakes Home");
      state.goBack();
      assert.equal(state.tab, "lines");
      assert.equal(state.linesSection, "depots");
      tick(5, "crew_status");
      await sleep(450);
      assert.equal(crewCalls, 2, "nothing reads Crew once left");
      assert.deepEqual(
        requests.filter((r) => !r.startsWith("GET ")),
        [],
      );
      assert.deepEqual([...new Set(requests)].sort(), [
        "GET /bootstrap",
        "GET /crew",
        "GET /events",
        "GET /home",
        "GET /timers",
      ]);
    } finally {
      stop();
    }
  });

  test("signed Crew → filtered Timers → recurrence detail → Back: one read per entry, one expiry refresh, coalesced ticks, no hidden reads, no POSTs", async () => {
    globalThis.document.hidden = false;
    let timerCalls = 0;
    let sse;
    const requests = [];
    const row = (id, by, due, extra = {}) => ({
      id,
      by,
      to: by,
      to_user: false,
      due,
      ...extra,
    });
    const at = (ms) => new Date(Date.now() + ms).toISOString();
    const day = 86_400_000;
    let items = [
      row("t1", "secretary", at(1_300)),
      row("t2", "secretary", at(day), { every: "1h", ends: at(3 * day) }),
      row("t3", "yardmaster", at(day + 3_600_000)),
    ];
    const inner = createMiniFetch({
      timers: (init) => {
        timerCalls++;
        assert.equal(
          new Headers(init.headers).get("X-Telegram-Init-Data"),
          "user=1&hash=ok",
        );
        return jsonResponse({ items, limited: false, partial: false });
      },
      crew: () =>
        jsonResponse({
          members: [{ name: "secretary", enabled: true, state: "stopped" }],
          limited: false,
          partial: false,
        }),
      onEvents: (init) =>
        sseResponse(init.signal, (c) => {
          sse = c;
        }),
    });
    globalThis.fetch = (url, init = {}) => {
      requests.push(
        `${init.method ?? "GET"} ${String(url).replace(/^.*\/api/, "")}`,
      );
      return inner(url, init);
    };
    const tick = (seq, kind) =>
      sse.enqueue(encoder.encode(`data: {"seq":${seq},"kind":"${kind}"}\n\n`));
    const state = new MiniState();
    const stop = state.run();
    try {
      await waitFor(() => Boolean(state.home && sse));
      const homeReads = () => requests.filter((r) => r === "GET /home").length;
      await sleep(450);
      const homeBase = homeReads();
      tick(1, "timer_set");
      await sleep(450);
      assert.equal(timerCalls, 0, "no hidden timers read");
      assert.equal(homeReads(), homeBase, "timer_set never wakes /home");
      state.selectTab("lines");
      state.selectLinesSection("crew");
      await waitFor(() => state.timers.list?.items.length === 3);
      assert.equal(timerCalls, 1);
      state.showTimers({ by: "secretary", member: "secretary" });
      state.timers.open = "t2";
      assert.equal(state.linesSection, "timers");
      assert.equal(timerCalls, 1, "section change reuses the shown read");
      // t1 comes due: exactly one revalidation, answered with the roll-over.
      items = [row("t1", "secretary", at(2 * day)), ...items.slice(1)];
      await waitFor(() => timerCalls === 2, 3_000);
      await sleep(1_600);
      assert.equal(timerCalls, 2, "one expiry refresh per (id, due)");
      assert.equal(state.timers.open, "t2", "expansion kept by id");
      // A removed open row clears the expansion; ticks coalesce.
      items = items.filter((t) => t.id !== "t2");
      tick(2, "timer_removed");
      tick(3, "timer_dropped");
      tick(4, "timer_set");
      await waitFor(() => state.timers.open === "");
      await sleep(450);
      assert.equal(timerCalls, 3, "burst coalesced into one read");
      tick(6, "timer");
      await waitFor(() => timerCalls === 4);
      await sleep(450);
      assert.equal(timerCalls, 4, "fired timer revalidates Timers once");
      assert.equal(homeReads(), homeBase, "no /home read from timer ticks");
      state.goBack();
      assert.equal(state.linesSection, "crew");
      assert.equal(state.crewFocus, "secretary");
      assert.equal(state.timers.by, "", "filter ends with the section");
      state.goBack();
      assert.equal(state.linesSection, "depots");
      const before = timerCalls;
      tick(5, "timer_set");
      await sleep(450);
      assert.equal(timerCalls, before, "nothing reads Timers once left");
      assert.deepEqual(
        requests.filter((r) => !r.startsWith("GET ")),
        [],
      );
    } finally {
      stop();
    }
  });

  test("signed roster → snapshot → Live → Pause → Back: one GET at a time, keyed by roster line, quiet when hidden, wiped on rotation and 403", async (t) => {
    globalThis.document.hidden = false;
    const start = Date.now();
    const trace = [];
    const requests = [];
    let sse;
    let secretaryKey = "k2";
    let held;
    const screens = { k1: "ym tail", k2: "sec tail", k3: "sec next" };
    const member = (name, line_key, status = "working") => ({
      name,
      enabled: true,
      state: "running",
      status,
      line_key,
    });
    const inner = createMiniFetch({
      crew: () =>
        jsonResponse({
          members: [
            member("yardmaster", "k1"),
            member("secretary", secretaryKey, "blocked"),
            { name: "archivist", enabled: true, state: "stopped" },
          ],
          limited: false,
          partial: false,
        }),
      timers: () => jsonResponse({ items: [], limited: false, partial: false }),
      crewScreen: async (key, init) => {
        assert.equal(
          new Headers(init.headers).get("X-Telegram-Init-Data"),
          "user=1&hash=ok",
        );
        if (key === "k1" && !held)
          await new Promise((res) => {
            held = res;
          });
        if (key === "k3" && screens.k3 === "expire")
          return jsonResponse({ error: "forbidden" }, 403);
        return jsonResponse({
          line_key: key,
          lines: screens[key],
          hidden: false,
        });
      },
      onEvents: (init) =>
        sseResponse(init.signal, (c) => {
          sse = c;
        }),
    });
    globalThis.fetch = (url, init = {}) => {
      const r = `${init.method ?? "GET"} ${String(url).replace(/^.*\/api/, "")}`;
      requests.push(r);
      trace.push(`${String(Date.now() - start).padStart(5)}ms ${r}`);
      return inner(url, init);
    };
    const screenReads = () =>
      requests.filter((r) => r.endsWith("/screen")).length;
    const state = new MiniState();
    const stop = state.run();
    const r = state.lineReader;
    try {
      await waitFor(() => Boolean(state.home && sse));
      state.selectTab("lines");
      state.selectLinesSection("crew");
      await waitFor(() => state.crew.roster?.members.length === 3);
      assert.equal(screenReads(), 0, "no read before an explicit tap");

      // Rapid A → B while A is delayed: B's screen only.
      r.open("yardmaster", "k1");
      r.open("secretary", "k2");
      await waitFor(() => r.screen?.lines === "sec tail");
      held();
      await sleep(30);
      assert.equal(r.screen.lines, "sec tail");
      assert.equal(r.name, "secretary");

      // Live polls at the 3 s cadence; Pause stops it.
      const before = screenReads();
      r.setLive(true);
      await waitFor(() => screenReads() === before + 2, 4_000);
      r.setLive(false);
      await sleep(3_200);
      assert.equal(screenReads(), before + 2, "paused: no further reads");

      // Hidden while Live: quiet; resume reads once.
      r.setLive(true);
      await waitFor(() => !r.loading);
      const hiddenAt = screenReads();
      setHidden(true);
      await sleep(3_200);
      assert.equal(screenReads(), hiddenAt, "hidden tab stays quiet");
      setHidden(false);
      await waitFor(() => screenReads() === hiddenAt + 1);

      // The roster rotates secretary's session: output wiped, Live off.
      secretaryKey = "k3";
      sse.enqueue(encoder.encode(`data: {"seq":9,"kind":"crew_status"}\n\n`));
      await waitFor(() => r.issue === "ended");
      assert.deepEqual([r.screen, r.live, r.key], [undefined, false, ""]);

      // Back closes the reader first, then leaves Crew.
      state.goBack();
      assert.deepEqual([state.linesSection, r.name], ["crew", ""]);
      state.goBack();
      assert.equal(state.linesSection, "depots");
      const left = screenReads();
      await sleep(100);

      // Reopen the new session; a 403 expires the whole app.
      state.selectLinesSection("crew");
      await waitFor(() => !state.crew.loading && state.crew.roster);
      screens.k3 = "expire";
      r.open("secretary", "k3");
      await waitFor(() => state.homeIssue === "expired");
      assert.deepEqual(
        [r.name, r.screen, state.crew.roster],
        ["", undefined, undefined],
      );
      r.open("secretary", "k3");
      await sleep(50);
      assert.equal(screenReads(), left + 1, "nothing reads after expiry");
      assert.deepEqual(
        requests.filter((x) => !x.startsWith("GET ")),
        [],
        "no writes",
      );
      assert.deepEqual(
        [...new Set(requests.filter((x) => x.includes("/crew/")))].sort(),
        ["GET /crew/k1/screen", "GET /crew/k2/screen", "GET /crew/k3/screen"],
      );
      t.diagnostic(`trace:\n${trace.join("\n")}`);
    } finally {
      stop();
    }
  });
});
