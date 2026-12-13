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

  test("theme switch re-syncs scheme, meta and native chrome without a remount", () => {
    const calls = [];
    const attrs = {};
    globalThis.document = {
      documentElement: { dataset: {} },
      querySelector: () => ({
        setAttribute: (k, v) => {
          attrs[k] = v;
        },
      }),
    };
    const app = {
      colorScheme: "dark",
      themeParams: { bg_color: "#101010", bottom_bar_bg_color: "not-a-color" },
      isVersionAtLeast: () => true,
      setBackgroundColor: (c) => calls.push(["bg", c]),
      setHeaderColor: (c) => calls.push(["header", c]),
      setBottomBarColor: (c) => calls.push(["bar", c]),
    };
    tg.matchTelegramChrome(app);
    assert.equal(document.documentElement.dataset.theme, "dark");
    app.colorScheme = "light";
    app.themeParams = { bg_color: "#fafafa", secondary_bg_color: "#eeeeee" };
    tg.matchTelegramChrome(app);
    assert.equal(document.documentElement.dataset.theme, "light");
    assert.equal(attrs.content, "#fafafa");
    assert.deepEqual(calls.slice(-3), [
      ["bg", "#fafafa"],
      ["header", "#fafafa"],
      ["bar", "#eeeeee"],
    ]);
    assert.deepEqual(calls.slice(0, 3)[2], ["bar", "#181A1B"]);
  });
});
