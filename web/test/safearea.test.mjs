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
