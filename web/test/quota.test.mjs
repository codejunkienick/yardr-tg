import assert from "node:assert/strict";
import { after, before, describe, test } from "node:test";
import { createServer } from "vite";

describe("quota tone and auto-expand", () => {
  let vite;
  let api;

  before(async () => {
    vite = await createServer({
      root: new URL("..", import.meta.url).pathname,
      logLevel: "silent",
      server: { middlewareMode: true, hmr: false },
    });
    api = await vite.ssrLoadModule("/src/api.ts");
  });

  after(async () => {
    await vite?.close();
  });

  test("healthy consumers stay idle while auto-expanding", () => {
    const healthy = [
      {
        provider: "claude",
        label: "5h",
        used_pct: 10,
        burned_by: ["group builders"],
      },
      {
        provider: "claude",
        label: "7d",
        used_pct: 5,
        burned_by: ["group builders"],
      },
    ];
    assert.equal(api.quotaTone(healthy[0]), "idle");
    assert.equal(api.quotaTone(healthy[1]), "idle");
    assert.equal(api.quotaShouldAutoExpand(healthy), true);
  });

  test("exhaustion requires actual evidence", () => {
    assert.equal(
      api.quotaTone({
        provider: "claude",
        label: "5h",
        used_pct: 98,
        exhausted: true,
        burned_by: ["builders"],
      }),
      "fault",
    );
    assert.equal(
      api.quotaTone({ provider: "codex", label: "daily", used_pct: 100 }),
      "fault",
    );
    assert.equal(
      api.quotaTone({
        provider: "claude",
        label: "5h",
        used_pct: 76,
        target_pct: 80,
      }),
      "wait",
    );
    assert.equal(
      api.quotaShouldAutoExpand([
        { provider: "claude", label: "5h", used_pct: 20 },
      ]),
      false,
    );
    assert.equal(
      api.quotaShouldAutoExpand([
        { provider: "claude", label: "5h", used_pct: 76, target_pct: 80 },
      ]),
      true,
    );
    const unmeasured = {
      provider: "grok",
      label: "daily",
      burned_by: ["reviewers"],
    };
    assert.equal(api.quotaTone(unmeasured), "idle");
    assert.equal(api.quotaShouldAutoExpand([unmeasured]), true);
  });
});
