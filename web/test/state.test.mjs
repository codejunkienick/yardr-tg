import assert from "node:assert/strict";
import { describe, test } from "node:test";
import { withVite } from "./vite.mjs";

describe("mini back stack and toasts", () => {
  let vite;
  let state;

  withVite(async (server) => {
    globalThis.window ??= {};
    globalThis.window.location ??= { pathname: "/mini", search: "" };
    globalThis.document ??= { hidden: false };
    vite = server;
    state = await vite.ssrLoadModule("/src/state.svelte.ts");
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
    await s.actionsFor("b1").cancelBead("stop", "r1");
    assert.equal(await s.addNote("draft"), false);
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

  test("Lines renders only configured stage routing metadata", async () => {
    const { render } = await vite.ssrLoadModule("svelte/server");
    const { default: Lines } = await vite.ssrLoadModule(
      "/src/LinesView.svelte",
    );
    const show = (route) =>
      render(Lines, {
        props: {
          home: {
            lines: [{ depot: "d", stages: [{ stage: "new", ...route }] }],
          },
          tr: (key, vars) => [key, ...Object.values(vars ?? {})].join(" "),
        },
      }).body;
    const html = show({
      model_family: "alpha",
      route_model: "alpha-large",
      route_avoid: "family:new,repair",
      route_prefer: 2,
    });
    assert.match(html, /mini.lines_family alpha/);
    assert.doesNotMatch(html, /alpha-large/);
    assert.match(html, /mini.lines_avoid family:new,repair/);
    assert.match(html, /mini.lines_prefer 2/);
    assert.match(show({ route_model: "beta" }), /mini.lines_model beta/);
    assert.doesNotMatch(show({}), /route-chips/);
  });

  test("goBack keeps LinesView backlog folds", () => {
    const s = new state.MiniState();
    assert.deepEqual(s.linesBacklog, {});
    s.linesBacklog = { depot: true };
    s.linesLandings = { depot: true };
    s.detailID = "b1";
    s.detail = { id: "b1", revision: "r1" };
    s.goBack();
    assert.equal(s.detailID, "");
    assert.deepEqual(s.linesBacklog, { depot: true });
    assert.deepEqual(s.linesLandings, { depot: true });
  });

  test("Back closes the sort chooser first; opening a parcel keeps selection and focus target", async () => {
    globalThis.fetch = async (url) => {
      const id = decodeURIComponent(String(url).split("/").pop() ?? "");
      return new Response(
        JSON.stringify({ id, title: id, state: "idle", asks: [], stops: [] }),
        {
          status: 200,
          headers: { "Content-Type": "application/json" },
        },
      );
    };
    const s = new state.MiniState();
    s.tab = "lines";
    s.sortOpen = true;
    s.goBack();
    assert.equal(s.sortOpen, false);
    assert.equal(
      s.tab,
      "lines",
      "Back dismissed the chooser before navigating",
    );
    s.tab = "parcels";
    await s.openDetail("p-7");
    assert.deepEqual([s.parcelSelectedID, s.parcelFocusID], ["p-7", "p-7"]);
    s.goBack();
    assert.equal(s.parcelSelectedID, "p-7");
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

  // Records "METHOD path" per request; a GET for an id in `held` waits until
  // released and rejects on abort like fetch does.
  function tracedFetch(trace, held = {}, onPost = () => ({ ok: true })) {
    return async (url, init = {}) => {
      const path = String(url).replace(/^.*\/mini\/api/, "");
      const method = init.method ?? "GET";
      trace.push(`${method} ${path}`);
      const reply = (body, status = 200) =>
        new Response(JSON.stringify(body), {
          status,
          headers: { "Content-Type": "application/json" },
        });
      if (method === "POST") {
        const [status, body] = [].concat(onPost(path, JSON.parse(init.body)));
        return reply(body, typeof status === "number" ? status : 200);
      }
      if (path === "/home") return reply({ counts: {}, parcels: [] });
      const id = decodeURIComponent(path.split("/").pop());
      const body = {
        id,
        title: id,
        revision: `rev-${id}`,
        asks: [],
        stops: [],
      };
      if (held[id]) {
        await new Promise((resolve, reject) => {
          held[id] = () => {
            delete held[id];
            resolve();
          };
          init.signal?.addEventListener("abort", () =>
            reject(new DOMException("aborted", "AbortError")),
          );
        });
      }
      return reply(body);
    };
  }

  test("root selection replaces context: A to B while A is delayed, child Back pops once", async () => {
    const trace = [];
    const held = { A: true };
    globalThis.fetch = tracedFetch(trace, held);
    const s = new state.MiniState();
    const slowA = s.selectParcel("A");
    await new Promise((resolve) => setTimeout(resolve, 5));
    await s.selectParcel("B");
    held.A?.();
    await slowA;
    assert.equal(s.detail?.id, "B", "the superseded read never lands");
    assert.equal(s.parcelSelectedID, "B");
    assert.ok(s.queueLabel === "" || s.queueLabel.startsWith("mini.queue"));

    await s.openDetail("B-child");
    assert.deepEqual(s.detailStack, ["B"]);
    // Selecting the shown child from the queue drops history but keeps it shown.
    const shown = s.detail;
    const child = s.selectParcel("B-child");
    assert.equal(s.detail, shown, "the shown child is not blanked");
    await child;
    assert.deepEqual([s.detail?.id, s.detailStack], ["B-child", []]);
    await s.openDetail("B");
    // A root change from the queue drops child history.
    const toC = s.selectParcel("C");
    assert.equal(s.detail, undefined, "the previous detail clears first");
    await toC;
    assert.deepEqual([s.detailID, s.detailStack], ["C", []]);
    // Same root id refreshes in place and keeps what is shown.
    s.mediaIndex = 1;
    const again = s.selectParcel("C");
    assert.deepEqual([s.detail?.id, s.mediaIndex], ["C", 1]);
    await again;
    s.mediaIndex = undefined;
    s.goBack();
    assert.deepEqual([s.detailID, s.parcelFocusID], ["", "C"]);
    assert.ok(
      trace.every((line) => line.startsWith("GET ")),
      trace.join(),
    );
  });

  test("an armed control for A never writes once B is shown; a stale revision is not replayed", async () => {
    const trace = [];
    const held = {};
    globalThis.fetch = tracedFetch(trace, held, () => [
      409,
      { error: "stale" },
    ]);
    const s = new state.MiniState();
    s.bootstrap = { ok: true, strings: {} };
    await s.selectParcel("A");
    const armedA = s.actionsFor("A");
    held.B = true;
    const toB = s.selectParcel("B");
    const move = { kind: "advance", label: "Go", to: "review" };
    for (const shown of ["loading", "loaded"]) {
      await armedA.writeBead(move, "", "rev-A");
      await armedA.toggleHold(true, "rev-A");
      await armedA.cancelBead("why", "rev-A");
      await armedA.openAsk("c1");
      assert.equal(await armedA.addNote("text"), false);
      assert.ok(!trace.some((line) => line.startsWith("POST")), shown);
      if (shown === "loading") {
        held.B();
        await toB;
      }
    }

    const reads = trace.length;
    await s.actionsFor("B").writeBead(move, "", "rev-old");
    assert.deepEqual(trace.slice(reads, reads + 1), ["POST /beads/B/move"]);
    assert.equal(trace.filter((line) => line.startsWith("POST")).length, 1);
    assert.equal(s.toast, "mini.stale_revision");
    assert.equal(s.writing, false);
    assert.equal(s.detail?.id, "B");
  });

  test("Hold double tap, failed note and one Undo keep the held revision and id", async () => {
    const writes = [];
    globalThis.fetch = tracedFetch([], {}, (path, body) => {
      writes.push([path, body]);
      return path.endsWith("/note")
        ? [500, {}]
        : [200, { ok: true, hold: body.hold, revision: "held" }];
    });
    const s = new state.MiniState();
    s.bootstrap = { ok: true, strings: {} };
    await s.selectParcel("A");
    const a = s.actionsFor("A");
    await Promise.all([
      a.toggleHold(true, "rev-A"),
      a.toggleHold(true, "rev-A"),
    ]);
    assert.equal(await a.addNote("draft"), false);
    s.runToastAction();
    s.runToastAction();
    assert.deepEqual(writes, [
      ["/beads/A/hold", { hold: true, revision: "rev-A" }],
      ["/beads/A/note", { text: "draft" }],
      ["/beads/A/hold", { hold: false, revision: "held" }],
    ]);
  });

  test("leaving the parcel disarms Hold undo, including a retained callback", async () => {
    const trace = [];
    globalThis.fetch = tracedFetch(trace, {}, () => [
      200,
      { ok: true, revision: "held" },
    ]);
    const s = new state.MiniState();
    await s.selectParcel("A");
    await s.actionsFor("A").toggleHold(true, "rev-A");
    const undo = s.toastAction.run;
    await s.selectParcel("B");
    assert.equal(s.toastAction, undefined);
    undo();
    assert.equal(trace.filter((line) => line.startsWith("POST")).length, 1);
  });

  test("refresh follows the same attachment and closes a removed pair even with occupied slots", async () => {
    const s = new state.MiniState();
    let media = ["a", "b", "c"].map((hash, note_seq) => ({
      hash,
      note_seq,
      type: "image/png",
    }));
    globalThis.fetch = async () => Response.json({ id: "A", media });
    await s.selectParcel("A");
    s.mediaCompare = [0, 1];
    media.reverse();
    await s.selectParcel("A");
    assert.deepEqual(s.mediaCompare, [2, 1]);
    media[1] = { ...media[1], note_seq: 42 };
    await s.selectParcel("A");
    assert.equal(s.mediaCompare, undefined);
    s.mediaIndex = 2;
    s.mediaNoteOpen = true;
    media.shift();
    await s.selectParcel("A");
    assert.equal(s.mediaIndex, 1);
    media = [];
    await s.selectParcel("A");
    assert.deepEqual([s.mediaIndex, s.mediaNoteOpen], [undefined, false]);
  });

  test("tab and Inbox changes unwind the open parcel; filters never substitute it", async () => {
    globalThis.fetch = tracedFetch([]);
    const s = new state.MiniState();
    await s.selectParcel("A");
    s.selectFilter("held");
    assert.deepEqual([s.detailID, s.parcelSelectedID], ["A", "A"]);
    await s.openDetail("A-child");
    s.selectTab("lines");
    assert.deepEqual(
      [s.tab, s.detailID, s.detail, s.detailStack],
      ["lines", "", undefined, []],
    );
    // From Lines the queue selection stays; Back returns to Lines with focus.
    await s.selectParcel("L");
    assert.deepEqual([s.parcelSelectedID, s.parcelFocusID], ["A", "L"]);
    s.goBack();
    assert.deepEqual([s.tab, s.detailID], ["lines", ""]);
    s.selectTab("parcels");
    await s.selectParcel("A");
    s.openInbox();
    assert.deepEqual(
      [s.inboxOpen, s.detailID, s.detail],
      [true, "", undefined],
    );
  });

  test("inbox selection, filter, back unwind, and disappeared-row clearing", async () => {
    let items = [
      {
        key: "ask:yt-1:1",
        kind: "ask",
        origin: "internal",
        at: "2026-12-12T10:20:00Z",
        sender: "yardmaster",
        title: "Switch?",
        bead: "yt-1",
        card_id: "ask:yt-1:1",
      },
      {
        key: "mail:2",
        kind: "peer",
        origin: "external",
        at: "2026-12-12T10:10:00Z",
        sender: "alex@imd",
        excerpt: "<b>plain text</b>",
      },
    ];
    const urls = [];
    globalThis.fetch = async (url) => {
      urls.push(String(url));
      assert.match(String(url), /\/inbox\?scope=(mine|crew)$/);
      return new Response(
        JSON.stringify({ items, unavailable: [], limited: [] }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    };
    const s = new state.MiniState();
    await s.openInbox();
    assert.equal(s.inboxOpen, true);
    assert.deepEqual(s.inboxCounts, { all: 2, internal: 1, external: 1 });

    s.selectInboxFilter("external");
    assert.equal(s.inboxFiltered.length, 1);
    s.selectInboxItem("mail:2");
    assert.equal(s.inboxSelectedItem?.key, "mail:2");
    // A filter that hides the selected item clears the selection.
    s.selectInboxFilter("internal");
    assert.equal(s.inboxSelectedKey, "");
    s.selectInboxFilter("external");
    s.selectInboxItem("mail:2");

    // Switching scope refetches with the scope and drops the selection.
    s.selectInboxScope("crew");
    assert.equal(s.inboxSelectedKey, "");
    assert.equal(s.inbox, undefined);
    await s.loadInbox();
    assert.ok(urls.at(-1).endsWith("/inbox?scope=crew"));
    s.selectInboxScope("mine");
    await s.loadInbox();
    assert.ok(urls.at(-1).endsWith("/inbox?scope=mine"));
    s.selectInboxItem("mail:2");

    // Refresh keeps selection when key still exists, clears when it disappears.
    await s.loadInbox();
    assert.equal(s.inboxSelectedKey, "mail:2");
    items = [items[0]];
    await s.loadInbox();
    assert.equal(s.inboxSelectedKey, "");

    // Narrow goBack unwinds item first (preserving filter), then exits inbox.
    s.selectInboxFilter("all");
    s.selectInboxItem("ask:yt-1:1");
    s.inboxWide = false;
    s.goBack();
    assert.equal(s.inboxOpen, true);
    assert.equal(s.inboxSelectedKey, "");
    assert.equal(s.inboxFocusKey, "ask:yt-1:1");
    assert.equal(s.inboxFilter, "all");
    s.goBack();
    assert.equal(s.inboxOpen, false);
    assert.equal(s.returnFocusInboxBtn, true);
  });

  test("late inbox response is ignored when superseded by a newer load", async () => {
    let releaseFirst;
    let call = 0;
    globalThis.fetch = async (_url, init) => {
      call++;
      if (call === 1) {
        return await new Promise((resolve, reject) => {
          init?.signal?.addEventListener("abort", () =>
            reject(new DOMException("aborted", "AbortError")),
          );
          releaseFirst = () =>
            resolve(
              new Response(
                JSON.stringify({
                  items: [
                    {
                      key: "mail:stale",
                      kind: "mail",
                      origin: "internal",
                      at: "2026-12-12T10:00:00Z",
                    },
                  ],
                  unavailable: [],
                  limited: [],
                }),
                {
                  status: 200,
                  headers: { "Content-Type": "application/json" },
                },
              ),
            );
        });
      }
      return new Response(
        JSON.stringify({
          items: [
            {
              key: "mail:fresh",
              kind: "mail",
              origin: "internal",
              at: "2026-12-12T10:05:00Z",
            },
          ],
          unavailable: [],
          limited: [],
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    };
    const s = new state.MiniState();
    const first = s.openInbox();
    const second = s.loadInbox();
    releaseFirst?.();
    await Promise.all([first, second]);
    assert.deepEqual(
      s.inbox?.items.map((i) => i.key),
      ["mail:fresh"],
    );
  });

  test("rapid mailbox switches discard even a late ask from the same scope", async () => {
    const pending = [];
    globalThis.fetch = () =>
      new Promise((resolve) =>
        pending.push((items) =>
          resolve(Response.json({ items, unavailable: [], limited: [] })),
        ),
      );
    const s = new state.MiniState();
    const first = s.openInbox();
    s.selectInboxScope("crew");
    s.selectInboxScope("mine");
    const ask = {
      key: "same",
      origin: "internal",
      kind: "ask",
      bead: "b",
      card_id: "old",
    };
    pending[2]([{ key: "same", kind: "mail", origin: "internal" }]);
    await new Promise((r) => setTimeout(r, 0));
    s.selectInboxItem("same");
    pending[1]([ask]);
    pending[0]([ask]);
    await first;
    assert.equal(s.inboxSelectedItem?.kind, "mail");
    globalThis.sessionStorage?.removeItem("mini.inbox_scope");
  });

  test("403 clears inbox, disables actions and stops retries until relaunch", async () => {
    let calls = 0;
    let status = 200;
    globalThis.fetch = async () => {
      calls++;
      if (status === 403) {
        return new Response(JSON.stringify({ error: "forbidden" }), {
          status: 403,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(
        JSON.stringify({
          items: [
            {
              key: "ask:yt-1:9",
              kind: "ask",
              origin: "internal",
              at: "2026-12-12T10:00:00Z",
              bead: "yt-1",
              card_id: "ask:yt-1:9",
            },
          ],
          unavailable: [],
          limited: [],
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    };
    const s = new state.MiniState();
    await s.openInbox();
    s.selectInboxItem("ask:yt-1:9");
    assert.equal(s.inbox?.items.length, 1);

    status = 403;
    await s.loadInbox();
    assert.equal(s.inbox, undefined);
    assert.equal(s.inboxSelectedKey, "");
    assert.equal(s.inboxIssue, "expired");
    const after403 = calls;
    await s.loadInbox();
    await s.retry();
    await s.openAskFor("yt-1", "ask:yt-1:9");
    s.selectTab("parcels");
    assert.equal(s.homeIssue, "expired");
    await s.selectParcel("yt-1");
    await s.retry();
    assert.equal(calls, after403);
  });

  test("openAskFor prevents double tap and failed handoff keeps view with refresh offer and no auto-retry", async () => {
    let posts = 0;
    let closed = 0;
    let releasePost;
    let nextStatus = 200;
    globalThis.window.Telegram = {
      WebApp: {
        initData: "user=1&hash=ok",
        close() {
          closed++;
        },
      },
    };
    globalThis.fetch = async (url, init) => {
      assert.equal(init.method, "POST");
      assert.equal(url, "/mini/api/beads/yt-1/open-ask");
      assert.deepEqual(JSON.parse(init.body), { card_id: "ask:yt-1:5" });
      posts++;
      if (releasePost === "wait") {
        await new Promise((resolve) => {
          releasePost = resolve;
        });
      }
      if (nextStatus !== 200) {
        return new Response(JSON.stringify({ error: "gone" }), {
          status: nextStatus,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(JSON.stringify({ ok: true }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    };

    const s = new state.MiniState();
    s.inboxOpen = true;
    // Empty args or stale inbox refuse to send.
    await s.openAskFor("", "ask:yt-1:5");
    await s.openAskFor("yt-1", "");
    s.inboxIssue = "offline";
    await s.openAskFor("yt-1", "ask:yt-1:5");
    assert.equal(posts, 0);
    s.inboxIssue = undefined;

    // Overlapping double tap sends only once.
    releasePost = "wait";
    nextStatus = 404;
    const p1 = s.openAskFor("yt-1", "ask:yt-1:5");
    const p2 = s.openAskFor("yt-1", "ask:yt-1:5");
    releasePost();
    await Promise.all([p1, p2]);
    assert.equal(posts, 1);
    assert.equal(closed, 0);
    assert.equal(s.inboxOpen, true);
    assert.equal(s.openingAsk, false);
    assert.ok(s.toastAction);
  });

  test("stale or 404 inbox ask stays disabled during pending retry and until revalidation", async () => {
    let posts = 0;
    let inboxMode = "ok";
    let releaseRetry;
    let postStatus = 404;

    const askItem = {
      key: "ask:yt-9:7",
      kind: "ask",
      origin: "internal",
      at: "2026-12-12T10:00:00Z",
      bead: "yt-9",
      card_id: "ask:yt-9:7",
      sender: "yor",
      title: "Approve deploy?",
    };

    globalThis.fetch = async (url, init) => {
      if (/\/inbox\?scope=/.test(String(url))) {
        if (inboxMode === "offline") {
          return new Response(JSON.stringify({ error: "unavailable" }), {
            status: 503,
            headers: { "Content-Type": "application/json" },
          });
        }
        if (inboxMode === "hold") {
          return await new Promise((resolve) => {
            releaseRetry = () =>
              resolve(
                new Response(
                  JSON.stringify({
                    items: [askItem],
                    unavailable: [],
                    limited: [],
                  }),
                  {
                    status: 200,
                    headers: { "Content-Type": "application/json" },
                  },
                ),
              );
          });
        }
        return new Response(
          JSON.stringify({
            items: [askItem],
            unavailable: [],
            limited: [],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (String(url).endsWith("/open-ask")) {
        posts++;
        assert.equal(init.method, "POST");
        if (postStatus !== 200) {
          return new Response(JSON.stringify({ error: "gone" }), {
            status: postStatus,
            headers: { "Content-Type": "application/json" },
          });
        }
        return new Response(JSON.stringify({ ok: true }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      throw new Error(`unexpected fetch: ${url}`);
    };

    const s = new state.MiniState();
    await s.openInbox();
    s.selectInboxItem(askItem.key);
    assert.equal(s.inboxSelectedAskStale, false);

    // 503 marks the cached ask stale; tapping Retry must keep it disabled while GET is pending.
    inboxMode = "offline";
    await s.loadInbox();
    assert.equal(s.inboxIssue, "offline");
    assert.equal(s.inboxSelectedAskStale, true);

    inboxMode = "hold";
    const pendingRetry = s.retry();
    assert.equal(s.inboxLoading, true);
    assert.equal(s.inboxSelectedAskStale, true);
    await s.openAskFor("yt-9", "ask:yt-9:7");
    assert.equal(posts, 0);

    // Successful revalidation re-enables the ask.
    releaseRetry();
    await pendingRetry;
    assert.equal(s.inboxSelectedAskStale, false);

    // A 404 on explicit tap disables that ask in UI/state until a successful refresh.
    postStatus = 404;
    await s.openAskFor("yt-9", "ask:yt-9:7");
    assert.equal(posts, 1);
    assert.equal(s.inboxSelectedAskStale, true);
    await s.openAskFor("yt-9", "ask:yt-9:7");
    assert.equal(posts, 1);

    // Parcel detail openAsk wrapper still works independently.
    s.detailID = "yt-9";
    s.detail = { id: "yt-9", title: "T", state: "wait", asks: [], stops: [] };
    postStatus = 200;
    await s.openAsk("ask:yt-9:7");
    assert.equal(posts, 2);

    // Back in inbox, successful refresh clears the stale-card mark.
    s.detailID = "";
    s.detail = undefined;
    inboxMode = "ok";
    await s.loadInbox();
    assert.equal(s.inboxSelectedAskStale, false);
  });

  test("stale-card mark survives an older in-flight GET until a post-rejection read succeeds", async () => {
    let posts = 0;
    let postStatus = 404;
    const pendingInbox = [];

    const askItem = {
      key: "ask:yt-10:8",
      kind: "ask",
      origin: "internal",
      at: "2026-12-12T10:00:00Z",
      bead: "yt-10",
      card_id: "ask:yt-10:8",
      sender: "yor",
      title: "Approve release?",
    };

    let holdNextInbox = false;
    globalThis.fetch = async (url, init) => {
      if (/\/inbox\?scope=/.test(String(url))) {
        if (holdNextInbox) {
          return await new Promise((resolve) => {
            pendingInbox.push((unavailable = []) =>
              resolve(
                new Response(
                  JSON.stringify({
                    items: [askItem],
                    unavailable,
                    limited: [],
                  }),
                  {
                    status: 200,
                    headers: { "Content-Type": "application/json" },
                  },
                ),
              ),
            );
          });
        }
        return new Response(
          JSON.stringify({ items: [askItem], unavailable: [], limited: [] }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (String(url).endsWith("/open-ask")) {
        posts++;
        assert.equal(init.method, "POST");
        return new Response(
          JSON.stringify(
            postStatus === 200 ? { ok: true } : { error: "stale" },
          ),
          {
            status: postStatus,
            headers: { "Content-Type": "application/json" },
          },
        );
      }
      throw new Error(`unexpected fetch: ${url}`);
    };

    const s = new state.MiniState();
    await s.openInbox();
    s.selectInboxItem(askItem.key);
    assert.equal(s.inboxSelectedAskStale, false);

    // 404 while an older GET is in flight: releasing that older partial response
    // must keep the card stale and block a second POST until a post-rejection GET finishes.
    holdNextInbox = true;
    const olderGet404 = s.loadInbox();
    assert.equal(pendingInbox.length, 1);

    postStatus = 404;
    await s.openAskFor("yt-10", "ask:yt-10:8");
    assert.equal(posts, 1);
    assert.equal(s.inboxSelectedAskStale, true);

    pendingInbox.shift()(["mail"]);
    await olderGet404;
    assert.equal(s.inboxSelectedAskStale, true);

    await s.openAskFor("yt-10", "ask:yt-10:8");
    assert.equal(posts, 1);

    // While a fresh follow-up GET started after the rejection is still pending,
    // the ask stays disabled and sends no POST.
    const freshGet = s.loadInbox();
    assert.equal(pendingInbox.length, 1);
    assert.equal(s.inboxSelectedAskStale, true);
    await s.openAskFor("yt-10", "ask:yt-10:8");
    assert.equal(posts, 1);

    // Once the post-rejection GET succeeds, the stale mark clears.
    pendingInbox.shift()([]);
    await freshGet;
    assert.equal(s.inboxSelectedAskStale, false);

    // Same ordering for 409 without any follow-up GET.
    const olderGet409 = s.loadInbox();
    assert.equal(pendingInbox.length, 1);

    postStatus = 409;
    await s.openAskFor("yt-10", "ask:yt-10:8");
    assert.equal(posts, 2);
    assert.equal(s.inboxSelectedAskStale, true);

    pendingInbox.shift()(["mail"]);
    await olderGet409;
    assert.equal(s.inboxSelectedAskStale, true);

    await s.openAskFor("yt-10", "ask:yt-10:8");
    assert.equal(posts, 2);
  });

  test("sources sheet unwinds before detail/list, handles missing enrichment, disappearing thread, and hostile external rows", async () => {
    const api = await vite.ssrLoadModule("/src/api.ts");
    let posts = 0;
    let payload = {
      items: [
        {
          key: "hook-thread:forgejo1",
          kind: "hook",
          origin: "external",
          at: "2026-12-12T10:25:00Z",
          source: "forgejo",
          title: "Retry uploads after a disconnect",
          thread: { title: "Retry uploads after a disconnect", count: 10 },
          deliveries: [
            {
              key: "notice:1",
              at: "2026-12-12T10:12:00Z",
              kind: "pull_request_review",
              author: "Mira",
              state: "changes_requested",
              excerpt: "Keep the upload ID",
            },
          ],
          receiver_key: "hook-rx:forgejo1",
        },
        {
          // Generic external notice without hook enrichment (no thread/deliveries/sources).
          key: "notice:99",
          kind: "hook",
          origin: "external",
          at: "2026-12-12T10:20:00Z",
          source: "homelab-alerts",
          title: "Homelab alert",
        },
        {
          // Hostile external row attempting to forge ask fields and internal origin.
          key: "hook-thread:hostile",
          kind: "hook",
          origin: "internal",
          at: "2026-12-12T10:21:00Z",
          source: "forgejo",
          sender: "<script>alert(1)</script>",
          title: "<img src=x onerror=alert(1)>",
          bead: "yt-99",
          card_id: "ask:yt-99:1",
        },
        {
          // Hostile external ask with external origin must never be eligible for chat handoff.
          key: "ask:forged:1",
          kind: "ask",
          origin: "external",
          at: "2026-12-12T10:22:00Z",
          sender: "mallory@peer",
          bead: "yt-99",
          card_id: "ask:yt-99:2",
        },
      ],
      unavailable: ["hooks"],
      limited: [],
    };

    globalThis.fetch = async (url, init) => {
      if (init?.method === "POST") {
        posts++;
        return new Response(JSON.stringify({ ok: true }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      assert.match(String(url), /\/inbox\?scope=mine$/);
      return new Response(JSON.stringify(payload), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    };

    const s = new state.MiniState();
    await s.openInbox();
    // Every hook and external row counts as external (forged internal origin on hook stays external).
    assert.deepEqual(s.inboxCounts, { all: 4, internal: 0, external: 4 });
    for (const item of s.inbox.items) {
      assert.equal(api.isExternalInboxItem(item), true);
      assert.equal(api.isEligibleLocalAsk(item), false);
    }

    // Source summary is never all-clear when hooks are unavailable, unknown, or empty.
    const partialSummary = api.summarizeHookSources(
      s.inbox.sources,
      s.inbox.unavailable,
      s.inbox.limited,
    );
    assert.equal(partialSummary.partial, true);
    assert.equal(partialSummary.count, 0);

    const mixedSummary = api.summarizeHookSources(
      [
        { key: "r1", source: "forgejo", status: "accepted" },
        { key: "r2", source: "homelab-alerts", status: "refused" },
        { key: "r3", source: "gh-webhook", status: "blocked" },
        { key: "r4", source: "custom", status: "bogus" },
      ],
      [],
      [],
    );
    assert.equal(mixedSummary.accepted, 1);
    assert.equal(mixedSummary.refused, 1);
    assert.equal(mixedSummary.blocked, 1);
    assert.equal(mixedSummary.unknown, 1);
    assert.equal(mixedSummary.partial, false);

    // Sources sheet closes via goBack() before leaving detail or list, and restores focus flag.
    s.inboxWide = false;
    s.selectInboxItem("hook-thread:forgejo1");
    s.openInboxSources();
    assert.equal(s.inboxSourcesOpen, true);
    s.goBack();
    assert.equal(s.inboxSourcesOpen, false);
    assert.equal(s.returnFocusSourcesBtn, true);
    assert.equal(s.inboxSelectedKey, "hook-thread:forgejo1");
    assert.equal(s.inboxOpen, true);

    // Disappearing selected thread clears selection on refresh without error.
    payload = {
      items: [payload.items[1]],
      sources: [{ key: "r2", source: "homelab-alerts", status: "refused" }],
      unavailable: [],
      limited: [],
    };
    await s.loadInbox();
    assert.equal(s.inboxSelectedKey, "");
    assert.equal(s.inboxSelectedItem, undefined);
    assert.equal(s.inbox.sources.length, 1);

    // 403 closes sources modal too.
    s.openInboxSources();
    assert.equal(s.inboxSourcesOpen, true);
    globalThis.fetch = async () =>
      new Response(JSON.stringify({ error: "forbidden" }), {
        status: 403,
        headers: { "Content-Type": "application/json" },
      });
    await s.loadInbox();
    assert.equal(s.inboxSourcesOpen, false);
    assert.equal(s.inboxIssue, "expired");
    assert.equal(posts, 0);
  });

  test("InboxSources renders a native modal <dialog> with focusable close controls", async () => {
    const { render } = await vite.ssrLoadModule("svelte/server");
    const { default: InboxSources } = await vite.ssrLoadModule(
      "/src/InboxSources.svelte",
    );
    const { body } = render(InboxSources, {
      props: {
        sources: [
          {
            key: "r1",
            source: "forgejo",
            status: "accepted",
            accepted_at: "2026-12-12T10:00:00Z",
          },
        ],
        partial: false,
        lang: "en",
        tr: (k) => k,
        onClose: () => {},
      },
    });
    assert.match(
      body,
      /<dialog[^>]*class="sheet-backdrop[^"]*"[^>]*aria-labelledby="sources-sheet-title"/,
    );
    assert.doesNotMatch(body, /role="dialog"/);
    assert.match(body, /class="icon-btn[^"]*"/);
    assert.match(body, /class="close-btn[^"]*"/);
  });

  test("InboxDetail keeps hook receiver status distinct and hostile copy inert", async () => {
    const { render } = await vite.ssrLoadModule("svelte/server");
    const { default: InboxDetail } = await vite.ssrLoadModule(
      "/src/InboxDetail.svelte",
    );
    const mk = (receiver_key, sources, extra = {}, wide = true) =>
      render(InboxDetail, {
        props: {
          item: {
            ...extra,
            key: "h1",
            kind: "hook",
            source: "forgejo",
            receiver_key,
            at: "2026-12-12T10:00:00Z",
            thread: { title: "T", count: 2 },
            deliveries: [
              {
                key: "d1",
                kind: "issue_comment",
                at: "2026-12-12T09:00:00Z",
                author: "<b>x</b>",
                excerpt: "<a href=http://e.x>http://e.x</a>",
              },
            ],
          },
          sources,
          wide,
          now: 0,
          lang: "en",
          stale: false,
          expired: false,
          openingAsk: false,
          openingCardID: "",
          tr: (k) => k,
          onBack: () => {},
          openAskFor: () => {},
        },
      }).body;
    assert.match(
      mk("r", [], { to: "<i>design</i>" }),
      /inbox_meta_to[\s\S]*&lt;i>design/,
    );
    assert.match(
      mk("r", []),
      /class="close-btn[^"]*"[^>]*aria-label="mini\.inbox_close"/,
    );
    assert.doesNotMatch(mk("r", [], {}, false), /close-btn/);
    const refused = mk("r1", [
      {
        key: "r1",
        source: "forgejo",
        status: "refused",
        refused_at: "2026-12-12T10:05:00Z",
        accepted_at: "2026-12-12T08:00:00Z",
      },
    ]);
    assert.match(refused, /mini\.inbox_status_refused/);
    assert.doesNotMatch(refused, /inbox_status_accepted/);
    assert.doesNotMatch(refused, /<b>x<\/b>|<a href/);
    const missing = mk("gone", []);
    assert.match(missing, /mini\.inbox_sources_no_data/);
    assert.doesNotMatch(missing, /inbox_status_accepted/);
  });
  test("a selected topic survives a coalesced update that grows it and clears on filter exclusion or removal", async () => {
    const topicItem = (n) => ({
      key: "topic:aa",
      kind: "topic",
      origin: "internal",
      at: `2026-12-12T10:1${n}:00Z`,
      sender: "yardmaster",
      excerpt: `m${n - 1}`,
      topic: {
        a: "nick",
        b: "yardmaster",
        count: n,
        messages: Array.from({ length: n }, (_, i) => ({
          seq: String(50 + i),
          at: `2026-12-12T10:1${i}:00Z`,
          from_a: i % 2 === 0,
          origin: "internal",
          excerpt: `m${i}`,
        })),
      },
    });
    let items = [topicItem(1)];
    const calls = [];
    globalThis.fetch = async (url, init) => {
      calls.push(`${init?.method ?? "GET"} ${url}`);
      return new Response(
        JSON.stringify({ items, unavailable: [], limited: [] }),
        { status: 200 },
      );
    };
    const s = new state.MiniState();
    await s.openInbox();
    s.selectInboxItem("topic:aa");
    items = [topicItem(2)];
    await s.loadInbox();
    assert.equal(s.inboxSelectedKey, "topic:aa");
    assert.deepEqual(
      s.inboxSelectedItem?.topic?.messages.map((m) => m.seq),
      ["50", "51"],
    );
    s.selectInboxFilter("external");
    assert.equal(s.inboxSelectedKey, "");
    s.selectInboxFilter("all");
    s.selectInboxItem("topic:aa");
    items = [];
    await s.loadInbox();
    assert.equal(s.inboxSelectedKey, "");
    assert.ok(calls.every((c) => /^GET \/mini\/api\/inbox\?scope=/.test(c)));
  });

  test("MailTopic renders oldest-first direction and trust before inert text; replies jump only within the topic", async () => {
    const { render } = await vite.ssrLoadModule("svelte/server");
    const { default: InboxDetail } = await vite.ssrLoadModule(
      "/src/InboxDetail.svelte",
    );
    const m = (seq, from, to, extra) => ({
      seq,
      at: "2026-12-12T10:00:00Z",
      from,
      to,
      from_a: from === "yardmaster",
      origin: "internal",
      ...extra,
    });
    const html = render(InboxDetail, {
      props: {
        item: {
          key: "topic:bb",
          kind: "topic",
          origin: "external",
          at: "2026-12-12T10:00:00Z",
          topic: {
            a: "yardmaster",
            b: "quartermaster@imd",
            count: 4,
            clipped: true,
            messages: [
              m("21", "qm@imd", "yardmaster", {
                origin: "external",
                hidden: true,
              }),
              m("27", "yardmaster", "qm@imd", {
                excerpt: "<img src=x onerror=alert(1)> https://e.x/a",
              }),
              m("44", "qm@imd", "yardmaster", {
                origin: "external",
                as: "artist",
                reply_to: "21",
                excerpt: "crop ok",
              }),
              m("57", "yardmaster", "qm@imd", {
                reply_unavailable: true,
                excerpt: "check again",
              }),
            ],
          },
        },
        sources: [],
        wide: true,
        now: 0,
        lang: "en",
        stale: false,
        expired: false,
        openingAsk: false,
        openingCardID: "",
        tr: (k, p) => (p ? `${k}${JSON.stringify(p)}` : k),
        onBack: () => {},
        openAskFor: () => {},
      },
    }).body;
    assert.deepEqual(
      [...html.matchAll(/data-seq="(\d+)"/g)].map((x) => x[1]),
      ["21", "27", "44", "57"],
    );
    assert.match(html, /mini\.inbox_topic_clipped/);
    assert.match(
      html,
      /inbox_untrusted_peer[\s\S]*inbox_hidden_content[\s\S]*&lt;img src=x/,
    );
    assert.doesNotMatch(html, /<img|<a /);
    // The in-topic reply quotes the older message's projection (withheld), never a raw preview.
    assert.match(
      html,
      /inbox_topic_mapped_as\{"user":"artist"\}[\s\S]*<button[^>]*class="quote[^"]*"[^>]*inbox_topic_jump\{&quot;seq&quot;:&quot;21&quot;\}[\s\S]*inbox_hidden_content[\s\S]*crop ok/,
    );
    assert.match(
      html,
      /inbox_topic_jump[\s\S]*inbox_origin_external[\s\S]*inbox_untrusted_peer[\s\S]*inbox_hidden_content/,
    );
    assert.equal((html.match(/<button[^>]*class="quote/g) ?? []).length, 1);
    assert.match(html, /inbox_topic_reply_unavailable[\s\S]*check again/);
  });

  test("CrewActivity reads only while shown, drops superseded answers, keeps stale rows offline and clears on 403", async () => {
    const { CrewActivity } = await vite.ssrLoadModule(
      "/src/linesActivity.svelte.ts",
    );
    const { RequestError } = await vite.ssrLoadModule("/src/api.ts");
    const roster = (name) => ({
      members: [{ name, enabled: true, state: "stopped" }],
      limited: false,
      partial: false,
    });
    const calls = [];
    let expired = 0;
    const a = new CrewActivity({
      quietMs: 60,
      onExpired: () => expired++,
      load: (signal) =>
        new Promise((res, rej) => {
          const call = { res, rej, aborted: false };
          signal.addEventListener("abort", () => {
            call.aborted = true;
          });
          calls.push(call);
        }),
    });
    const settle = () => new Promise((r) => setTimeout(r, 5));
    a.refresh();
    a.signal();
    assert.equal(calls.length, 0, "no read while hidden");
    a.show();
    a.refresh();
    assert.ok(calls[0].aborted);
    calls[1].res(roster("new"));
    calls[0].res(roster("old"));
    await settle();
    assert.equal(a.roster.members[0].name, "new");
    await new Promise((r) => setTimeout(r, 80));
    assert.equal(calls.length, 3, "one quiet revalidation");
    assert.equal(a.loading, false, "quiet read shows no spinner");
    calls[2].rej(new RequestError(0));
    await settle();
    assert.equal(a.issue, "offline");
    assert.equal(a.roster.members[0].name, "new", "last roster kept as stale");
    a.hide();
    await new Promise((r) => setTimeout(r, 80));
    assert.equal(calls.length, 3, "hidden: no quiet reads");
    a.show();
    calls[3].rej(new RequestError(403));
    await settle();
    assert.equal(a.roster, undefined);
    assert.equal(a.issue, "expired");
    assert.equal(expired, 1);
    a.hide();
    a.show();
    assert.equal(calls.length, 4, "expired stays closed");
  });

  test("LineReader: one read at a time, drops superseded lines, polls only live and visible, wipes on change and expiry", async () => {
    const { LineReader } = await vite.ssrLoadModule(
      "/src/linesActivity.svelte.ts",
    );
    const { RequestError } = await vite.ssrLoadModule("/src/api.ts");
    const calls = [];
    let expired = 0;
    let ended = 0;
    const r = new LineReader({
      pollMs: 40,
      onExpired: () => expired++,
      onEnded: () => ended++,
      load: (key, signal) =>
        new Promise((res, rej) => {
          const call = {
            key,
            aborted: false,
            ok: (lines, k = key) => res({ line_key: k, lines, hidden: false }),
            rej,
          };
          signal.addEventListener("abort", () => {
            call.aborted = true;
          });
          calls.push(call);
        }),
    });
    const settle = () => new Promise((res) => setTimeout(res, 5));
    const wait = (ms) => new Promise((res) => setTimeout(res, ms));
    const roster = (...members) => ({
      members,
      limited: false,
      partial: false,
    });

    // A → B while A is delayed: A is aborted and its late answer dropped.
    r.open("a", "ka");
    r.open("a", "ka");
    assert.equal(calls.length, 1, "same line: one snapshot");
    r.open("b", "kb");
    assert.ok(calls[0].aborted);
    calls[0].ok("secret of a");
    calls[1].ok("b1");
    await settle();
    assert.equal(r.screen.lines, "b1");
    assert.ok(r.capturedAt);
    await wait(60);
    assert.equal(calls.length, 2, "paused: no polling");

    // Live: one request at a time, at pollMs, only while visible.
    r.setLive(true);
    assert.equal(calls.length, 3);
    r.refresh();
    assert.equal(calls.length, 3, "refresh waits for the read in flight");
    calls[2].ok("b2");
    await wait(60);
    assert.equal(calls.length, 4, "next poll after pollMs");
    r.pause();
    assert.ok(calls[3].aborted, "hide aborts");
    await wait(60);
    assert.equal(calls.length, 4, "hidden stays quiet");
    r.resume();
    assert.equal(calls.length, 5, "resume reads again while Live");
    calls[4].rej(new RequestError(503));
    await settle();
    assert.equal(
      r.screen.lines,
      "b2",
      "transient failure keeps the last screen",
    );
    assert.ok(r.failedAt && !r.issue);
    r.setLive(false);
    await wait(60);
    assert.equal(calls.length, 5, "Pause stops polling");

    // A new generation ends the read: wiped, Live off, retry refused.
    r.setLive(true);
    calls[5].ok("b3");
    await settle();
    r.sync(roster({ name: "b", line_key: "kb2" }));
    assert.deepEqual(
      [r.name, r.key, r.issue, r.live, r.screen],
      ["b", "", "ended", false, undefined],
    );
    r.refresh();
    r.setLive(true);
    await wait(60);
    assert.equal(
      calls.length,
      6,
      "no read against the new generation without an explicit open",
    );

    // 404 and a mismatched answer wipe; a vanished member never moves to a neighbour.
    r.open("b", "kb2");
    calls[6].rej(new RequestError(404));
    await settle();
    assert.deepEqual(
      [r.name, r.key, r.issue, r.screen, ended],
      ["b", "", "ended", undefined, 1],
    );
    r.open("b", "kb2");
    assert.equal(calls.length, 7, "an ended key is never read again");
    r.open("c", "kc");
    calls[7].ok("not c", "kx");
    await settle();
    assert.deepEqual(
      [r.key, r.issue, r.screen, r.live],
      ["kc", "unavailable", undefined, false],
    );
    r.refresh();
    calls[8].ok("c1");
    await settle();
    r.sync(roster({ name: "d", line_key: "kd" }));
    assert.deepEqual([r.name, r.issue, r.screen], ["c", "ended", undefined]);

    // Close twice, then 403 expires for good.
    r.close();
    r.close();
    assert.deepEqual([r.name, r.key, r.screen], ["", "", undefined]);
    r.open("d", "kd");
    calls[9].rej(new RequestError(403));
    await settle();
    assert.equal(expired, 1);
    assert.deepEqual([r.name, r.screen], ["", undefined]);
    r.open("d", "kd");
    assert.equal(calls.length, 10, "expired stays closed");
  });

  test("crew rows peek only live keyed lines; the reader is text-only, read-only and renders each state apart", async () => {
    const { render } = await vite.ssrLoadModule("svelte/server");
    const { default: CrewView } = await vite.ssrLoadModule(
      "/src/CrewView.svelte",
    );
    const run = (name, status, line_key) => ({
      name,
      enabled: true,
      state: "running",
      status,
      line_key,
      model: "opus",
      model_source: "live",
      context_pct: 64,
    });
    const roster = {
      members: [
        run("ym", "working", "k1"),
        run("sec", "blocked", "k2"),
        run("nokey", "idle"),
        { ...run("off", "idle", "old"), enabled: false },
        { name: "arch", enabled: true, state: "stopped" },
      ],
      limited: false,
      partial: false,
    };
    const tr = (k, v) => (v ? `${k}${JSON.stringify(v)}` : k);
    const html = (reader) =>
      render(CrewView, {
        props: {
          roster,
          loading: false,
          stale: false,
          error: false,
          now: Date.now(),
          lang: "en",
          tr,
          reader,
        },
      }).body;
    const reader = (o) => ({
      name: "",
      key: "",
      live: false,
      loading: false,
      open() {},
      refresh() {},
      setLive() {},
      ...o,
    });
    const peeks = (body) =>
      [...body.matchAll(/data-crew-peek="([^"]+)"/g)].map((m) => m[1]);
    assert.deepEqual(peeks(html(reader())), ["ym", "sec"]);
    assert.deepEqual(peeks(html(undefined)), [], "no reader, no peek");
    const at = Date.parse("2026-12-13T09:00:09Z");
    const screen = (lines, hidden = false) => ({
      line_key: "k2",
      lines,
      hidden,
    });
    const open = (o) => html(reader({ name: "sec", key: "k2", ...o }));
    const cases = [
      [
        { screen: screen("<b>x</b>"), capturedAt: at, live: true },
        /&lt;b>x&lt;\/b>[\s\S]*crew_peek_pause/,
      ],
      [{ screen: screen("", true), capturedAt: at }, /crew_peek_withheld/],
      [{ screen: screen("  \n") }, /crew_peek_blank/],
      [
        { screen: screen("old"), capturedAt: at, failedAt: at + 3000 },
        /crew_peek_stale[\s\S]*crew_peek_retry[\s\S]*>old</,
      ],
      [
        { issue: "unavailable", failedAt: at },
        /crew_peek_unavailable[\s\S]*crew_peek_retry/,
      ],
      [
        { issue: "ended", key: "" },
        /crew_peek_ended[\s\S]*crew_peek_open_current/,
      ],
      [{}, /mini\.loading/],
    ];
    for (const [o, want] of cases) {
      const body = open(o);
      assert.match(body, want);
      assert.match(body, /class="crew-row[^"]* selected" data-crew="sec"/);
      if (o.issue === "ended")
        assert.doesNotMatch(
          body,
          /who-sub|crew_peek_paused|live-btn|term-screen/,
        );
      else
        assert.match(
          body,
          /who-sub[^>]*>mini\.crew_model_live\{"model":"opus"\} · mini\.crew_context\{"pct":64\}/,
        );
      for (const forbidden of [
        /interrupt/i,
        /<a\b/,
        /<input/,
        /<textarea/,
        /contenteditable/,
        /method=/,
      ])
        assert.doesNotMatch(body, forbidden);
    }
    const gone = html(reader({ name: "left", issue: "ended" }));
    assert.match(gone, /crew_no_session/);
    assert.doesNotMatch(
      gone,
      /crew-row[^"]* selected|crew_peek_open_current/,
      "never a neighbour",
    );
  });

  test("CrewView words, missing versus measured context, bounded bars and empty/partial states", async () => {
    const { render } = await vite.ssrLoadModule("svelte/server");
    const { default: CrewView } = await vite.ssrLoadModule(
      "/src/CrewView.svelte",
    );
    const now = Date.parse("2026-12-12T12:00:00Z");
    const run = (status, extra = {}) => ({
      name: status,
      enabled: true,
      state: "running",
      status,
      started_at: "2026-12-12T10:00:00Z",
      ...extra,
    });
    const html = (roster, issue) =>
      render(CrewView, {
        props: {
          roster,
          loading: false,
          stale: issue === "offline",
          error: !!issue,
          now,
          tr: (k, v) => (v ? `${k}${JSON.stringify(v)}` : k),
        },
      }).body;
    const body = html(
      {
        members: [
          run("working", {
            model: "opus",
            model_source: "live",
            context_pct: 0,
            context_at: "2026-12-12T11:58:00Z",
          }),
          run("blocked", {
            context_pct: 140,
            context_at: "2026-12-12T11:59:58Z",
          }),
          run("idle"),
          run("thinking"),
          {
            name: "archivist",
            enabled: true,
            state: "stopped",
            model: "sonnet",
            model_source: "configured",
          },
          { name: "off", enabled: false, state: "failed" },
          { name: "odd", enabled: true, state: "unknown" },
        ],
        limited: false,
        partial: true,
      },
      "offline",
    );
    const rows = [...body.matchAll(/data-crew="([^"]+)"[\s\S]*?<\/li>/g)].map(
      (m) => m[0],
    );
    const has = (i, text) => assert.ok(rows[i].includes(text), `${i}: ${text}`);
    has(0, ">mini.crew_running<");
    has(0, 'crew_context{"pct":0}');
    has(0, "width:0%");
    has(0, "crew_sampled_ago");
    has(1, "mini.crew_waiting");
    has(1, 'crew_context{"pct":140}');
    has(1, "width:100%");
    has(1, "crew_sampled_now");
    has(2, "mini.crew_idle");
    has(2, "crew_context_unknown");
    has(3, "mini.crew_running_unknown");
    has(4, 'crew_model_configured{"model":"sonnet"}');
    has(4, "crew_no_session");
    has(5, "mini.crew_disabled");
    has(6, "mini.crew_unknown");
    for (const text of [
      "mini.crew_partial",
      "mini.crew_stale",
      'crew_live{"count":4}',
    ])
      assert.ok(body.includes(text), text);
    assert.ok(!body.includes("crew_failed"), "disabled outranks failed");
    assert.match(
      html({ members: [], limited: false, partial: false }),
      /mini\.crew_empty/,
    );
    assert.doesNotMatch(html(undefined, "offline"), /mini\.loading|crew_empty/);
  });

  const timerRow = (id, by, due, extra = {}) => ({
    id,
    by,
    to: by,
    to_user: false,
    due,
    ...extra,
  });
  const trk = (k, v) => (v ? `${k}${JSON.stringify(v)}` : k);

  test("parseTimers fails closed and counts never read as zero when incomplete", async () => {
    const { parseTimers } = await vite.ssrLoadModule("/src/api.ts");
    const { countFor } = await vite.ssrLoadModule("/src/timerFormat.ts");
    const due = "2026-12-14T09:00:00Z";
    const list = parseTimers({
      items: [
        timerRow("a", "x", due, { extra: 1 }),
        timerRow("a", "x", due),
        timerRow("b", "x", "soon"),
        timerRow("c", "x", due, { unless: { bead: "p", drops_when: "never" } }),
        timerRow("d", "y", due, {
          unless: { bead: "p", drops_when: "closed" },
        }),
        { id: "e", by: "x" },
      ],
      limited: false,
    });
    assert.equal(list.partial, true);
    assert.deepEqual(
      list.items.map((t) => t.id),
      ["a", "d"],
    );
    assert.throws(() => parseTimers({ items: [] }));
    const exact = {
      items: [timerRow("a", "x", due)],
      limited: false,
      partial: false,
    };
    const kinds = (l, stale, name) => countFor(l, stale, name).kind;
    assert.equal(kinds(exact, false, "x"), "exact");
    assert.equal(kinds(exact, false, "y"), "none");
    assert.equal(kinds({ ...exact, limited: true }, false, "x"), "lower");
    assert.equal(kinds({ ...exact, partial: true }, false, "y"), "unknown");
    assert.equal(kinds(exact, true, "y"), "unknown");
    assert.equal(kinds(undefined, false, "x"), "unknown");
  });

  test("TimersView words zone, once and recurring rows, safe text, hidden reasons, due now and filter states", async () => {
    const { render } = await vite.ssrLoadModule("svelte/server");
    const { default: TimersView } = await vite.ssrLoadModule(
      "/src/TimersView.svelte",
    );
    const { TimersActivity } = await vite.ssrLoadModule(
      "/src/linesActivity.svelte.ts",
    );
    const now = Date.parse("2026-12-13T09:00:00Z");
    const make = (items, o = {}) => {
      const a = new TimersActivity({ load: async () => ({}), onExpired() {} });
      a.data = { items, limited: false, partial: false, ...o.list };
      Object.assign(a, o.sel);
      a.issue = o.issue;
      return a;
    };
    const html = (a) =>
      render(TimersView, {
        props: { timers: a, now, lang: "en", tr: trk, timeZone: "UTC" },
      }).body;
    const items = [
      timerRow("t1", "yardmaster", "2026-12-13T08:59:59Z", {
        reason: "see <b>docs/release.md</b> https://x.test/a?b=1",
      }),
      timerRow("t2", "secretary", "2026-12-14T09:12:00Z", {
        to: "Nick",
        to_user: true,
        every: "7d",
        ends: "2026-12-16T18:00:00Z",
        reason_hidden: true,
        unless: {
          bead: "p-1",
          stage: "approved",
          drops_when: "reached_or_closed",
        },
      }),
      timerRow("t3", "secretary", "2026-12-13T11:30:00Z", { every: "1h" }),
    ];
    const body = html(make(items, { sel: { open: "t2" } }));
    assert.match(body, /timers-date[^>]*>Dec 13 · UTC</);
    assert.match(body, /aria-expanded="true"[^>]*aria-controls="timer-t2"/);
    assert.equal(
      (body.match(/aria-expanded/g) ?? []).length,
      3,
      "one disclosure per id",
    );
    assert.match(
      body,
      /role="status">mini\.timers_due_now</,
      "due now said once",
    );
    assert.match(
      body,
      /see &lt;b>docs\/release\.md&lt;\/b> https:\/\/x\.test\/a\?b=1/,
      "text only",
    );
    assert.ok(!body.includes("<a "), "no active links");
    assert.match(body, /yardmaster → mini\.timers_self/);
    assert.match(body, /secretary → Nick/);
    const detail = body.slice(body.indexOf('id="timer-t2"'));
    for (const t of [
      "timers_reason_hidden",
      'timers_target_user{"name":"Nick"}',
      'timers_every{"span":"7d"}',
      "Dec 16",
      'timers_unless_stage{"bead":"p-1","stage":"approved"}',
    ])
      assert.ok(detail.includes(t), t);
    assert.ok(!body.includes("cancel"), "no manage controls");
    assert.doesNotMatch(
      html(make(items, { sel: { open: "t3" } })),
      /timers_unless\b/,
      "no condition when none",
    );
    assert.match(
      html(make(items, { sel: { open: "t3" } })),
      /timers_no_end/,
      "recurring with no end",
    );
    const filtered = html(make(items, { sel: { by: "secretary" } }));
    assert.match(filtered, /timers_filter\{"name":"secretary"\}/);
    assert.ok(!filtered.includes('data-timer="t1"'));
    assert.match(
      html(make(items, { sel: { by: "ghost" } })),
      /timers_filtered_empty/,
    );
    assert.match(html(make([])), /timers_empty/);
    const lim = html(
      make(items, { list: { limited: true, partial: true }, issue: "offline" }),
    );
    for (const t of ["timers_limited", "timers_partial", "timers_stale"])
      assert.ok(lim.includes(t), t);
    const down = make([], { issue: "offline" });
    down.data = undefined;
    assert.match(html(down), /timers_unavailable/);
  });

  test("CrewView counts timers by setter, links a count to the filter and previews three on wide Crew", async () => {
    const { render } = await vite.ssrLoadModule("svelte/server");
    const { default: CrewView } = await vite.ssrLoadModule(
      "/src/CrewView.svelte",
    );
    const { TimersActivity } = await vite.ssrLoadModule(
      "/src/linesActivity.svelte.ts",
    );
    const a = new TimersActivity({ load: async () => ({}), onExpired() {} });
    const due = "2026-12-14T09:00:00Z";
    a.data = {
      items: ["a", "b", "c", "d"].map((id, i) =>
        timerRow(id, i ? "y" : "x", due, { to: "x" }),
      ),
      limited: false,
      partial: false,
    };
    const roster = {
      members: ["x", "y", "z"].map((name) => ({
        name,
        enabled: true,
        state: "stopped",
      })),
      limited: false,
      partial: false,
    };
    const view = (reader) =>
      render(CrewView, {
        props: {
          roster,
          loading: false,
          stale: false,
          error: false,
          now: 0,
          tr: trk,
          timers: a,
          showTimers() {},
          reader,
        },
      }).body;
    const body = view();
    const row = (n) =>
      body.match(new RegExp(`data-crew="${n}"[\\s\\S]*?</li>`))[0];
    assert.match(
      row("x"),
      /<button[^>]*class="crew-timers[^"]*"[^>]*aria-label="[^"]*timers_by_member_count[^"]*timers_count\{\\&quot;count\\&quot;:1\}[^"]*"[\s\S]*timers_count\{"count":1\}/,
    );
    assert.match(row("y"), /timers_count\{"count":3\}/);
    assert.ok(
      row("z").includes("mini.timers_count_none") &&
        !row("z").includes("<button"),
      "genuine zero is text",
    );
    assert.equal(
      (body.match(/class="next-row[ "]/g) ?? []).length,
      3,
      "next three only",
    );
    // An open terminal takes the Next timers slot; closed, the slot returns.
    const reader = (name) => ({
      name,
      key: name && "k",
      live: false,
      loading: false,
    });
    const reading = view(reader("x"));
    assert.match(reading, /id="crew-reader"/);
    assert.doesNotMatch(reading, /next-timers|next-row/);
    assert.match(reading, /timers_count\{"count":3\}/, "counts stay on rows");
    const closed = view(reader(""));
    assert.doesNotMatch(closed, /id="crew-reader"/);
    assert.equal((closed.match(/class="next-row[ "]/g) ?? []).length, 3);
  });

  test("TimersView partial answers never read as complete, keeps a focus target and zones DST rows", async () => {
    const { render } = await vite.ssrLoadModule("svelte/server");
    const { default: TimersView } = await vite.ssrLoadModule(
      "/src/TimersView.svelte",
    );
    const { TimersActivity } = await vite.ssrLoadModule(
      "/src/linesActivity.svelte.ts",
    );
    const now = Date.parse("2026-12-13T09:00:00Z");
    const make = (items, o = {}) => {
      const a = new TimersActivity({ load: async () => ({}), onExpired() {} });
      a.data = { items, limited: false, partial: false, ...o.list };
      Object.assign(a, o.sel);
      return a;
    };
    const html = (a, o = {}) =>
      render(TimersView, {
        props: {
          timers: a,
          now: o.now ?? now,
          lang: "en",
          tr: trk,
          timeZone: o.tz ?? "UTC",
        },
      }).body;
    for (const b of [
      html(make([])),
      html(make([timerRow("t1", "x", "2026-12-13T10:00:00Z")])),
    ])
      assert.match(b, /<h2[^>]*id="timers-title"[^>]*tabindex="-1"/);
    assert.match(html(make([])), /timers-count[^>]*>0</);
    assert.match(
      html(make([], { sel: { by: "ghost" } })),
      /timers_filtered_empty/,
    );
    const part = html(
      make([], { list: { partial: true }, sel: { by: "secretary" } }),
    );
    assert.ok(
      !part.includes("timers_filtered_empty") && !part.includes("timers_empty"),
      "no complete wording",
    );
    assert.match(part, /timers_partial/);
    assert.match(part, /timers_show_all/);
    assert.match(part, /timers-count[^>]*>0\+</);
    const unfiltered = html(make([], { list: { limited: true } }));
    assert.ok(!unfiltered.includes("timers_empty"));
    assert.match(unfiltered, /timers_limited/);
    assert.ok(!unfiltered.includes("timers_show_all"), "no filter to clear");
    const rows = html(
      make(
        [
          timerRow("t1", "x", "2026-12-13T10:00:00Z"),
          timerRow("t2", "x", "2026-12-13T11:00:00Z"),
        ],
        { list: { partial: true } },
      ),
    );
    assert.match(rows, /timers-count[^>]*>2\+</);
    const la = (due) =>
      html(make([timerRow("t1", "x", due)]), {
        now: Date.parse("2026-01-15T12:00:00Z"),
        tz: "America/Los_Angeles",
      });
    const across = la("2026-07-15T17:00:00Z");
    assert.match(across, /timers-date[^>]*>[^<]*PST</);
    assert.match(across, /t-time[^>]*>[^<]*PDT</);
    assert.doesNotMatch(
      la("2026-01-20T18:00:00Z"),
      /t-time[^>]*>[^<]*(PST|PDT)</,
      "header zone covers same-zone rows",
    );
  });

  test("CrewView count buttons name the member count with its lower-bound or stale qualifier", async () => {
    const { render } = await vite.ssrLoadModule("svelte/server");
    const { default: CrewView } = await vite.ssrLoadModule(
      "/src/CrewView.svelte",
    );
    const { TimersActivity } = await vite.ssrLoadModule(
      "/src/linesActivity.svelte.ts",
    );
    const due = "2026-12-14T09:00:00Z";
    const view = (list, issue) => {
      const a = new TimersActivity({ load: async () => ({}), onExpired() {} });
      a.data = list;
      a.issue = issue;
      return render(CrewView, {
        props: {
          roster: {
            members: [{ name: "x", enabled: true, state: "stopped" }],
            limited: false,
            partial: false,
          },
          loading: false,
          stale: false,
          error: false,
          now: 0,
          tr: trk,
          timers: a,
          showTimers() {},
        },
      }).body;
    };
    const label = (body) =>
      body.match(/aria-label="([^"]*timers_by_member_count[^"]*)"/)[1];
    const items = [
      timerRow("a", "x", due, { to: "x" }),
      timerRow("b", "x", due, { to: "x" }),
    ];
    const exact = label(
      view({ items, limited: false, partial: false }, undefined),
    );
    assert.ok(exact.includes("timers_count{\\&quot;count\\&quot;:2}"), exact);
    const lower = label(view({ items, limited: true, partial: false }));
    assert.ok(lower.includes("timers_count_lower"), lower);
    const stale = label(
      view({ items, limited: false, partial: false }, "offline"),
    );
    assert.ok(stale.includes("timers_count_stale"), stale);
  });

  test("TimersActivity never revalidates while idle: entry, signal, refresh and re-entry only", async (t) => {
    const { TimersActivity } = await vite.ssrLoadModule(
      "/src/linesActivity.svelte.ts",
    );
    const list = { items: [], limited: false, partial: false };
    let calls = 0;
    const a = new TimersActivity({
      onExpired() {},
      load: async () => {
        calls++;
        return list;
      },
    });
    t.mock.timers.enable({ apis: ["setTimeout"] });
    try {
      const flush = async () => {
        for (let i = 0; i < 10; i++) await Promise.resolve();
      };
      a.show();
      await flush();
      assert.equal(calls, 1, "entry reads once");
      for (let i = 0; i < 4; i++) {
        t.mock.timers.tick(30_000);
        await flush();
      }
      assert.equal(calls, 1, "no idle revalidation");
      a.signal();
      t.mock.timers.tick(1_000);
      await flush();
      assert.equal(calls, 2, "event signal still reads");
      a.refresh();
      await flush();
      assert.equal(calls, 3, "manual refresh still reads");
      a.hide();
      a.show();
      await flush();
      assert.equal(calls, 4, "re-entry reads again");
    } finally {
      a.hide();
      t.mock.timers.reset();
    }
  });
});
