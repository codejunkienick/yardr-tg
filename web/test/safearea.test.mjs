import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { describe, test } from "node:test";
import { fileURLToPath } from "node:url";

const src = join(dirname(fileURLToPath(import.meta.url)), "..", "src");
const read = (name) => readFileSync(join(src, name), "utf8");

describe("telegram fullscreen safe-area tokens", () => {
  test("base.css defines shared tokens from browser and telegram insets", () => {
    const css = read("base.css");
    for (const [side, token] of [
      ["top", "--sa-t"],
      ["right", "--sa-r"],
      ["bottom", "--sa-b"],
      ["left", "--sa-l"],
    ]) {
      const start = css.indexOf(`${token}:`);
      assert.ok(start >= 0, `${token} is defined`);
      const decl = css.slice(start, css.indexOf(";", start));
      for (const part of [
        `env(safe-area-inset-${side}, 0px)`,
        `var(--tg-safe-area-inset-${side}, 0px)`,
        `var(--tg-content-safe-area-inset-${side}, 0px)`,
      ]) {
        assert.ok(decl.includes(part), `${token} combines ${part}`);
      }
    }
  });

  test("chrome clears the telegram overlay through the tokens", () => {
    // Outer chrome now owns the side insets and the bottom navigation.
    const shell = read("App.svelte");
    assert.match(
      shell,
      /\.app\s*{[^}]*padding-inline: var\(--sa-l\) var\(--sa-r\)/,
    );
    assert.match(shell, /\.phoneShell[^}]*padding-top: var\(--sa-t\)/);
    assert.match(shell, /\.tabbar[^}]*var\(--sa-b\)/);
    for (const [file, tokens] of [
      [
        "App.svelte",
        ["var(--sa-t)", "var(--sa-b)", "var(--sa-l)", "var(--sa-r)"],
      ],
      ["InboxView.svelte", ["var(--sa-t)"]],
      ["InboxDetail.svelte", ["var(--sa-t)", "var(--sa-b)"]],
      ["MediaViewer.svelte", ["var(--sa-t)", "var(--sa-b)"]],
      ["MediaCompare.svelte", ["var(--sa-t)", "var(--sa-b)"]],
    ]) {
      const body = read(file);
      for (const token of tokens) {
        assert.ok(body.includes(token), `${file} uses ${token}`);
      }
    }
  });

  test("no raw env() safe-area survives outside the token definitions", () => {
    for (const file of readdirSync(src)) {
      if (!file.endsWith(".css") && !file.endsWith(".svelte")) continue;
      const body = read(file).replace(/--sa-[trbl]:[^;]+;/g, "");
      assert.ok(
        !body.includes("env(safe-area-inset"),
        `${file} uses raw env() safe-area`,
      );
    }
  });
});

describe("viewport-fill app height", () => {
  test("shells size from --app-height, stable height only on mobile sheets", () => {
    const css = read("base.css");
    assert.ok(
      css.includes("--app-height: var(--tg-viewport-stable-height, 100dvh);"),
      "base.css defaults --app-height to the stable height",
    );
    assert.match(
      css,
      /:root\[data-viewport-fill="true"\]\s*{[^}]*--app-height:\s*100dvh/,
      "fullscreen/desktop flag fills the viewport",
    );
    assert.match(
      css,
      /@media \(min-width: 821px\)\s*{\s*:root\s*{[^}]*--app-height:\s*100dvh/,
      "wide viewports fill the viewport",
    );
    assert.match(css, /#app\s*{[^}]*height: var\(--app-height\)/);
    const shell = read("App.svelte");
    assert.match(shell, /\.app\s*{[^}]*height: var\(--app-height\)/);
    assert.match(
      shell,
      /style:max-height=\{keyboard \? `calc\(100dvh - /,
      "keyboard max-height override stays",
    );
    assert.ok(
      !shell.includes("--tg-viewport-stable-height"),
      "App.svelte no longer clamps to the stable height",
    );
    const uses = css.match(/var\(--tg-viewport-stable-height/g) ?? [];
    assert.equal(uses.length, 1, "stable height survives only in --app-height");
  });
});
