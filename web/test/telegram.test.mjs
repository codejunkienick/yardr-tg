import assert from "node:assert/strict";
import { describe, test } from "node:test";
import { withVite } from "./vite.mjs";

globalThis.window = {
  location: { search: "" },
  Telegram: { WebApp: {} },
};

describe("telegram desktop fullscreen", () => {
  let tg;

  withVite(async (vite) => {
    tg = await vite.ssrLoadModule("/src/telegram.ts");
  });

  test("valid Telegram start parameters take priority over bead links", () => {
    window.location.search = "?lang=en&bead=yardr-6q6v";
    assert.equal(tg.parseStartBead(), "yardr-6q6v");
    tg.webApp.initDataUnsafe = { start_param: "bead_b1" };
    assert.equal(tg.parseStartBead(), "b1");
    tg.webApp.initDataUnsafe.start_param = "bead_../bad";
    assert.equal(tg.parseStartBead(), "yardr-6q6v");
    window.location.search = "?bead=a%2Fb";
    assert.equal(tg.parseStartBead(), "");
    delete tg.webApp.initDataUnsafe;
    window.location.search = "";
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
    const palette = new Map();
    const style = {
      setProperty: (key, value) => palette.set(key, value),
      removeProperty: (key) => palette.delete(key),
      getPropertyValue: (key) =>
        palette.get(key) ?? (key === "--selected" ? "#dfedff" : "#ffffff"),
    };
    globalThis.getComputedStyle = () => style;
    globalThis.document = {
      documentElement: { dataset: {}, style },
      querySelector: () => ({
        setAttribute: (k, v) => {
          attrs[k] = v;
        },
      }),
    };
    const app = {
      colorScheme: "dark",
      themeParams: {
        bg_color: "#101010",
        bottom_bar_bg_color: "not-a-color",
        button_color: "#ffeebb",
        button_text_color: "#101010",
      },
      isVersionAtLeast: () => true,
      setBackgroundColor: (c) => calls.push(["bg", c]),
      setHeaderColor: (c) => calls.push(["header", c]),
      setBottomBarColor: (c) => calls.push(["bar", c]),
    };
    tg.matchTelegramChrome(app);
    assert.equal(document.documentElement.dataset.theme, "dark");
    assert.equal(palette.get("--btn"), "#ffeebb");
    assert.equal(palette.get("--accent-ink"), "#101010");
    app.colorScheme = "light";
    app.themeParams = {
      bg_color: "#fafafa",
      secondary_bg_color: "#eeeeee",
      hint_color: "#777777",
      button_color: "#ffffdd",
      button_text_color: "#ffffff",
      accent_text_color: "red",
      text_color: "#121212",
    };
    tg.matchTelegramChrome(app);
    assert.equal(document.documentElement.dataset.theme, "light");
    assert.equal(palette.get("--main"), "#121212");
    for (const token of ["--btn", "--accent-ink", "--accent", "--secondary"])
      assert(!palette.has(token));
    assert.equal(attrs.content, "#fafafa");
    assert.deepEqual(calls.slice(-3), [
      ["bg", "#fafafa"],
      ["header", "#fafafa"],
      ["bar", "#eeeeee"],
    ]);
    assert.deepEqual(calls.slice(0, 3)[2], ["bar", "#181A1B"]);
  });

  test("desktop and fullscreen flag viewport fill, mobile sheets do not", () => {
    for (const [platform, isFullscreen, filled] of [
      ["tdesktop", false, true],
      ["tdesktop", undefined, true],
      ["macos", false, true],
      ["ios", true, true],
      ["android", true, true],
      [undefined, true, true],
      ["ios", false, false],
      ["android", undefined, false],
      [undefined, undefined, false],
      [undefined, false, false],
    ]) {
      globalThis.document = { documentElement: { dataset: {} } };
      const stop = tg.syncViewportFill({ platform, isFullscreen });
      assert.equal(
        document.documentElement.dataset.viewportFill,
        filled ? "true" : undefined,
        `${platform}/${isFullscreen} fills: ${filled}`,
      );
      stop();
    }
    globalThis.document = { documentElement: { dataset: {} } };
    assert.doesNotThrow(() => tg.syncViewportFill(undefined)());
    assert.doesNotThrow(() => tg.syncViewportFill(null)());
  });

  test("fullscreen and viewport changes re-sync, cleanup unsubscribes", () => {
    globalThis.document = { documentElement: { dataset: {} } };
    const listeners = new Map();
    const offed = [];
    const app = {
      platform: "ios",
      isFullscreen: false,
      onEvent: (type, cb) => listeners.set(type, cb),
      offEvent: (type, cb) => {
        if (listeners.get(type) === cb) offed.push(type);
      },
    };
    const stop = tg.syncViewportFill(app);
    assert.equal(document.documentElement.dataset.viewportFill, undefined);
    assert.deepEqual([...listeners.keys()].sort(), [
      "fullscreenChanged",
      "viewportChanged",
    ]);
    app.isFullscreen = true;
    listeners.get("fullscreenChanged")();
    assert.equal(document.documentElement.dataset.viewportFill, "true");
    app.isFullscreen = false;
    listeners.get("viewportChanged")();
    assert.equal(document.documentElement.dataset.viewportFill, undefined);
    // A stale flag from an earlier fill is cleared on a non-fill sync.
    document.documentElement.dataset.viewportFill = "true";
    listeners.get("viewportChanged")();
    assert.equal(document.documentElement.dataset.viewportFill, undefined);
    stop();
    assert.deepEqual(offed.sort(), ["fullscreenChanged", "viewportChanged"]);
  });
});
