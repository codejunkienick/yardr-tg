import assert from "node:assert/strict";
import { after, before, describe, test } from "node:test";
import { createServer } from "vite";

globalThis.window = {};

describe("telegram desktop fullscreen", () => {
  let vite;
  let tg;

  before(async () => {
    vite = await createServer({
      root: new URL("..", import.meta.url).pathname,
      logLevel: "silent",
      server: { middlewareMode: true, hmr: false },
    });
    tg = await vite.ssrLoadModule("/src/telegram.ts");
  });

  after(async () => {
    await vite?.close();
  });

  test("only tdesktop and macos count as desktop", () => {
    assert.equal(tg.isDesktopTelegramPlatform("tdesktop"), true);
    assert.equal(tg.isDesktopTelegramPlatform("macos"), true);
    for (const p of [
      "ios",
      "android",
      "web",
      "weba",
      "webk",
      "unigram",
      "",
      undefined,
      null,
      0,
      {},
    ]) {
      assert.equal(tg.isDesktopTelegramPlatform(p), false);
    }
  });

  test("desktop prefers fullscreen, everything else expands", () => {
    const run = (platform, fs, ex) => {
      const seen = [];
      const app = { platform };
      if (fs) {
        app.requestFullscreen = () => {
          seen.push("fs");
          if (fs === "throw") throw new Error("denied");
        };
      }
      if (ex) {
        app.expand = () => {
          seen.push("ex");
          if (ex === "throw") throw new Error("denied");
        };
      }
      tg.expandForPlatform(app);
      return seen;
    };
    assert.deepEqual(run("tdesktop", true, true), ["fs"]);
    assert.deepEqual(run("macos", true, true), ["fs"]);
    assert.deepEqual(run("tdesktop", false, true), ["ex"]);
    assert.deepEqual(run("tdesktop", "throw", true), ["fs", "ex"]);
    assert.deepEqual(run("ios", true, true), ["ex"]);
    assert.deepEqual(run("android", true, true), ["ex"]);
    assert.deepEqual(run(undefined, true, true), ["ex"]);
    assert.deepEqual(run("tdesktop", true, "throw"), ["fs"]);
    assert.deepEqual(run("ios", true, "throw"), ["ex"]);
    assert.doesNotThrow(() => tg.expandForPlatform(undefined));
    assert.doesNotThrow(() => tg.expandForPlatform(null));
    assert.doesNotThrow(() => tg.expandForPlatform({}));
  });
});
