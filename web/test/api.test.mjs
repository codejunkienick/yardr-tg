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
  let inboxTopicOf;
  let topicTrust;
  let visibleParcels;
  let parcelStatus;
  let crewPhase;
  let parseCrewRoster;
  let parseCrewScreen;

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
      inboxTopicOf,
      topicTrust,
      visibleParcels,
      parcelStatus,
      crewPhase,
      parseCrewRoster,
      parseCrewScreen,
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

  test("topic payloads are validated; peer topics stay External with the newest inbound trust", () => {
    const msg = (seq, origin, as) => ({
      seq,
      at: "2026-12-12T10:00:00Z",
      from_a: origin === "internal",
      origin,
      as,
    });
    const topic = {
      key: "topic:ab",
      kind: "topic",
      origin: "external",
      at: "2026-12-12T10:00:00Z",
      topic: {
        a: "design",
        b: "art@east",
        count: 3,
        messages: [
          msg("7", "external", "artist"),
          msg("9", "external"),
          msg("12", "internal"),
        ],
      },
    };
    assert.equal(inboxTopicOf(topic), topic.topic);
    // Latest outbound: the row keeps External and the newest inbound trust (untrusted).
    assert.equal(isExternalInboxItem(topic), true);
    assert.deepEqual(topicTrust(topic.topic), { as: undefined });
    assert.deepEqual(
      topicTrust({
        ...topic.topic,
        messages: [msg("7", "external", "artist"), msg("12", "internal")],
      }),
      { as: "artist" },
    );
    assert.equal(
      topicTrust({ ...topic.topic, messages: [msg("12", "internal")] }),
      undefined,
    );
    for (const bad of [
      { ...topic, kind: "mail" },
      { ...topic, topic: { ...topic.topic, messages: [] } },
      {
        ...topic,
        topic: {
          ...topic.topic,
          messages: [{ ...msg("1", "internal"), seq: 1 }],
        },
      },
      {
        ...topic,
        topic: { ...topic.topic, messages: [msg("1e3", "internal")] },
      },
    ]) {
      assert.equal(inboxTopicOf(bad), undefined);
    }
    assert.deepEqual(inboxFilterCounts([topic]), {
      all: 1,
      internal: 0,
      external: 1,
    });
  });

  test("parcel queue keeps filters overlapping and ETA order with absent rank last", () => {
    const p = (id, filters, eta_rank) => ({ id, filters, eta_rank });
    const parcels = [
      p("a", { in_transit: true }),
      p("b", { in_transit: true, held: true }, 2),
      p("c", { in_transit: true }, 0),
      p("d", { moving: true }, 1),
    ];
    const ids = (list) => list.map((x) => x.id);
    assert.deepEqual(ids(visibleParcels(parcels, "in_transit", "attention")), [
      "a",
      "b",
      "c",
    ]);
    assert.deepEqual(ids(visibleParcels(parcels, "in_transit", "eta")), [
      "c",
      "b",
      "a",
    ]);
    assert.deepEqual(ids(visibleParcels(parcels, "held", "attention")), ["b"]);
    assert.deepEqual(visibleParcels(null, "held", "eta"), []);
  });

  test("parcel status separates asks, holds, quiet defaults, working and idle", () => {
    const tr = (key, v = {}) =>
      `${key}${Object.values(v)
        .map((x) => `:${x}`)
        .join("")}`;
    const now = Date.parse("2026-12-13T10:00:00Z");
    const later = "2026-12-13T10:09:00Z";
    const st = (parcel) => parcelStatus({ id: "x", ...parcel }, now, "en", tr);
    assert.deepEqual(
      st({ open_ask: true, ask_number: 3, ask_count: 2, default_at: later }),
      {
        kind: "ask",
        reason: "mini.needs_answer · mini.ask_label_more:3:1",
      },
    );
    const held = st({ held: true, remark: "waiting on CI", default_at: later });
    assert.equal(held.kind, "held");
    assert.match(
      held.reason,
      /^mini\.held_prefix:waiting on CI · mini\.will_default · /,
    );
    assert.equal(st({ default_at: later }).kind, "default");
    assert.equal(
      st({ working: true, model: "opus" }).reason,
      "mini.status_running · opus",
    );
    assert.equal(st({ parked_move: true }).kind, "parked");
    assert.deepEqual(st({}), { kind: "idle", reason: "mini.waiting" });
  });
  test("crewScreen is one paired GET by the encoded roster key and fails closed on its answer", async () => {
    const calls = [];
    let body = { line_key: "a/b", lines: "ok", hidden: false, extra: 1 };
    globalThis.fetch = async (url, init) => {
      calls.push([
        String(url),
        init.method ?? "GET",
        new Headers(init.headers).get("X-Telegram-Init-Data"),
      ]);
      return { ok: true, status: 200, json: async () => body };
    };
    const api = miniAPI("init");
    const signal = new AbortController().signal;
    assert.deepEqual(await api.crewScreen("a/b", signal), {
      line_key: "a/b",
      lines: "ok",
      hidden: false,
    });
    assert.deepEqual(calls, [["/mini/api/crew/a%2Fb/screen", "GET", "init"]]);
    await assert.rejects(
      api.crewScreen("", signal),
      (e) => e instanceof RequestError && e.status === 404,
    );
    assert.equal(calls.length, 1, "no read without a key");
    body = { line_key: "k", lines: "x", hidden: true };
    await assert.rejects(api.crewScreen("k", signal), isStatusZero);
    for (const bad of [
      null,
      { line_key: "k", lines: 1, hidden: false },
      { line_key: "k", lines: "" },
      { lines: "", hidden: false },
    ])
      assert.throws(() => parseCrewScreen(bad));
    assert.deepEqual(
      parseCrewScreen({ line_key: "k", lines: "", hidden: true }),
      { line_key: "k", lines: "", hidden: true },
    );
  });

  test("crew holds and login override idle only for the live session", () => {
    const row = { name: "a", state: "running", enabled: true, status: "idle" };
    const phase = (extra) =>
      crewPhase(
        parseCrewRoster({ limited: false, members: [{ ...row, ...extra }] })
          .members[0],
      ).key;
    assert.equal(phase({ nudge_stalled: true }), "mini.crew_stalled");
    assert.equal(phase({ login_screen: true }), "mini.crew_login");
    assert.equal(phase({ login_led: true }), "mini.crew_login_led");
    assert.equal(
      phase({ state: "stopped", nudge_stalled: true }),
      "mini.crew_stopped",
    );
  });

  test("parseCrewRoster fails closed on the envelope and drops bad or prior-session fields", () => {
    for (const bad of [
      null,
      {},
      { members: {}, limited: false },
      { members: [], limited: "no" },
    ])
      assert.throws(() => parseCrewRoster(bad));
    const at = "2026-12-12T10:00:00Z";
    const got = parseCrewRoster({
      limited: true,
      future: { x: 1 },
      members: [
        {
          name: "ym",
          enabled: true,
          state: "running",
          status: "working",
          context_pct: 0,
          context_at: at,
          line_key: "k",
          config: { token: "x" },
        },
        {
          name: "sec",
          enabled: true,
          state: "running",
          status: "napping",
          context_pct: 40,
        },
        {
          name: "arch",
          enabled: true,
          state: "stopped",
          status: "idle",
          started_at: at,
          context_pct: 30,
          context_at: at,
          line_key: "old",
        },
        { name: "new", enabled: true, state: "paused", model: "m" },
        { name: "ym", enabled: true, state: "running" },
        { name: "", enabled: true, state: "running" },
        { name: "neg", enabled: true, state: "running", context_pct: -1 },
        { name: 7, enabled: true, state: "running" },
      ],
    });
    assert.deepEqual(got, {
      limited: true,
      partial: true,
      members: [
        {
          name: "ym",
          enabled: true,
          state: "running",
          status: "working",
          started_at: undefined,
          model: undefined,
          model_source: undefined,
          context_pct: 0,
          context_at: at,
          line_key: "k",
        },
        {
          name: "sec",
          enabled: true,
          state: "running",
          status: "unknown",
          started_at: undefined,
          model: undefined,
          model_source: undefined,
          context_pct: undefined,
          context_at: undefined,
          line_key: undefined,
        },
        {
          name: "arch",
          enabled: true,
          state: "stopped",
          status: undefined,
          started_at: undefined,
          model: undefined,
          model_source: undefined,
          context_pct: undefined,
          context_at: undefined,
          line_key: undefined,
        },
        {
          name: "new",
          enabled: true,
          state: "unknown",
          status: undefined,
          started_at: undefined,
          model: "m",
          model_source: "configured",
          context_pct: undefined,
          context_at: undefined,
          line_key: undefined,
        },
      ],
    });
  });
});
