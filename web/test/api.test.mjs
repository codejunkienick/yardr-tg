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

  function isStatusZero(err) {
    return err instanceof RequestError && err.status === 0;
  }

  before(async () => {
    vite = await createServer({
      root: new URL("..", import.meta.url).pathname,
      logLevel: "silent",
      server: { middlewareMode: true, hmr: false },
    });
    ({ miniAPI, RequestError, formatDuration } =
      await vite.ssrLoadModule("/src/api.ts"));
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
});
