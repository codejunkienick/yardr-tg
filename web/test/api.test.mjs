import assert from "node:assert/strict";
import { after, before, describe, test } from "node:test";
import { createServer } from "vite";

globalThis.window = {
  location: { pathname: "/mini", search: "" },
};

// A connection drop after the response headers: status arrived, body fails.
function droppedBody() {
  const drop = async () => {
    throw new TypeError("connection dropped after headers");
  };
  return { ok: true, status: 200, json: drop, blob: drop };
}

describe("miniAPI body reads", () => {
  let vite;
  let miniAPI;
  let RequestError;
  let formatDuration;
  let filterInboxItems;
  let inboxFilterCounts;
  let isEligibleLocalAsk;
  let isExternalInboxItem;

  function isStatusZero(err) {
    return err instanceof RequestError && err.status === 0;
  }

  before(async () => {
    vite = await createServer({
      root: new URL("..", import.meta.url).pathname,
      logLevel: "silent",
      server: { middlewareMode: true, hmr: false },
    });
    ({
      miniAPI,
      RequestError,
      formatDuration,
      filterInboxItems,
      inboxFilterCounts,
      isEligibleLocalAsk,
      isExternalInboxItem,
    } = await vite.ssrLoadModule("/src/api.ts"));
  });

  after(async () => {
    await vite?.close();
  });

  test("a GET body drop retries once and returns the retry body", async () => {
    let fetches = 0;
    globalThis.fetch = async () => {
      fetches++;
      if (fetches === 1) return droppedBody();
      return { ok: true, status: 200, json: async () => ({ ok: true }) };
    };
    const result = await miniAPI("init").json("/bootstrap");
    assert.deepEqual(result, { ok: true });
    assert.equal(fetches, 2);
  });

  test("a persistent GET body drop surfaces RequestError(0)", async () => {
    let fetches = 0;
    globalThis.fetch = async () => {
      fetches++;
      return droppedBody();
    };
    await assert.rejects(
      miniAPI("init").media("b1", "h1", new AbortController().signal),
      isStatusZero,
    );
    assert.equal(fetches, 2);
  });

  test("a POST body drop surfaces RequestError(0) without replaying", async () => {
    let fetches = 0;
    globalThis.fetch = async () => {
      fetches++;
      return droppedBody();
    };
    await assert.rejects(
      miniAPI("init").json("/beads/b1/move", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: "{}",
      }),
      isStatusZero,
    );
    assert.equal(fetches, 1);
  });

  test("formatDuration localizes units via tr and falls back to English", () => {
    const ru = {
      "mini.duration_seconds": "{s}с",
      "mini.duration_minutes": "{m}мин",
      "mini.duration_hours": "{h}ч",
      "mini.duration_hours_minutes": "{h}ч {m}мин",
    };
    const tr = (key, args = {}) =>
      ru[key].replace(/\{(\w+)\}/g, (_, k) => String(args[k]));
    assert.equal(formatDuration(12, tr), "12с");
    assert.equal(formatDuration(125, tr), "2мин");
    assert.equal(formatDuration(7200, tr), "2ч");
    assert.equal(formatDuration(7500, tr), "2ч 5мин");
    assert.equal(formatDuration(7500), "2h 5m");
    assert.equal(formatDuration(0, tr), "");
  });

  test("inbox endpoint retries GET once and helpers classify filtered counts and external items", async () => {
    let calls = 0;
    const payload = {
      items: [
        {
          key: "ask:yt-1:7",
          kind: "ask",
          origin: "internal",
          at: "2026-12-12T10:20:00Z",
          sender: "yardmaster",
          title: "Switch queues?",
          bead: "yt-1",
          card_id: "ask:yt-1:7",
        },
        {
          key: "mail:10",
          kind: "reply",
          origin: "internal",
          at: "2026-12-12T10:15:00Z",
          sender: "yor",
          excerpt: "Older reply without preview",
          reply_to: "9",
        },
        {
          key: "mail:11",
          kind: "peer",
          origin: "external",
          at: "2026-12-12T10:10:00Z",
          sender: "kai@tanaki",
          as: "kai",
          excerpt: "<img src=x onerror=alert(1)> https://evil.example",
        },
        {
          key: "notice:12",
          kind: "hook",
          origin: "external",
          at: "2026-12-12T10:05:00Z",
          source: "forgejo",
        },
      ],
      unavailable: [],
      limited: ["mail"],
      future_field: true,
    };
    globalThis.fetch = async (url, init) => {
      calls++;
      assert.equal(url, "/mini/api/inbox?scope=mine");
      assert.equal(init.headers.get("X-Telegram-Init-Data"), "init");
      if (calls === 1) return droppedBody();
      return { ok: true, status: 200, json: async () => payload };
    };
    const res = await miniAPI("init").inbox(new AbortController().signal);
    assert.equal(calls, 2);
    assert.deepEqual(inboxFilterCounts(res.items), {
      all: 4,
      internal: 2,
      external: 2,
    });
    assert.equal(filterInboxItems(res.items, "internal").length, 2);
    assert.equal(filterInboxItems(res.items, "external").length, 2);
    // Absent answered_preview stays undefined on older replies.
    assert.equal(res.items[1].answered_preview, undefined);
    // Mapped peer remains external and ineligible for local ask handoff; external text stays verbatim.
    assert.equal(isExternalInboxItem(res.items[2]), true);
    assert.equal(isEligibleLocalAsk(res.items[2]), false);
    assert.equal(
      res.items[2].excerpt,
      "<img src=x onerror=alert(1)> https://evil.example",
    );
    assert.equal(isEligibleLocalAsk(res.items[0]), true);
    assert.equal(isEligibleLocalAsk({ ...res.items[0], card_id: "" }), false);
  });
});
