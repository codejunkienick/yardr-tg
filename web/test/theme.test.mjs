import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { describe, test } from "node:test";
import { fileURLToPath } from "node:url";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const read = (name) => readFileSync(join(root, "src", name), "utf8");

const block = (css, selector) => {
  const start = css.indexOf(selector);
  assert.ok(start >= 0, `${selector} is defined`);
  return css.slice(start, css.indexOf("}", start));
};

const declarations = (text) => {
  const out = new Map();
  for (const [, name, value] of text.matchAll(/--([\w-]+)\s*:\s*([^;]+);/g)) {
    out.set(name, value.trim());
  }
  return out;
};

const css = read("base.css");
const dark = declarations(block(css, ":root {"));
const light = declarations(block(css, ':root[data-theme="light"] {'));
const tokens = (theme) => (theme === "light" ? light : dark);

// Resolve a token to #rrggbb with Telegram variables unset, so the theme
// falls back to the client-independent values the tests pin.
const resolveValue = (value, theme) => {
  const ref = /^var\((--[\w-]+)(?:,([\s\S]+))?\)$/.exec(value.trim());
  if (!ref) return value.trim();
  const [, name, fallback] = ref;
  if (name.startsWith("--tg-")) return resolveValue(fallback ?? "", theme);
  const hit = tokens(theme).has(name.slice(2)) ? tokens(theme) : dark;
  return resolveValue(hit.get(name.slice(2)) ?? "", theme);
};

const resolve = (name, theme) => {
  const hit =
    theme === "light" && light.has(name) ? light.get(name) : dark.get(name);
  assert.ok(hit !== undefined, `--${name} is defined for ${theme}`);
  const hex = resolveValue(hit, theme);
  assert.match(hex, /^#[0-9a-fA-F]{6}$/, `--${name} resolves for ${theme}`);
  return hex;
};

const luminance = (hex) => {
  const [r, g, b] = [0, 2, 4].map((i) => {
    const v = Number.parseInt(hex.slice(1 + i, 3 + i), 16) / 255;
    return v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
};

const ratio = (a, b) => {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x);
  return (hi + 0.05) / (lo + 0.05);
};

describe("mini app theme tokens", () => {
  test("status words keep WCAG AA contrast on card and page", () => {
    for (const theme of ["dark", "light"]) {
      for (const surface of [
        "--surface",
        "--bg",
        "--inset",
        "--selected",
        "--bar-bg",
        "--wait-tint",
      ]) {
        const bg = resolve(surface.slice(2), theme);
        for (const ink of [
          "--main",
          "--muted",
          "--accent",
          "--focus-ring",
          "--run-text",
          "--idle-text",
          "--wait-text",
          "--fault-text",
        ]) {
          const fg = resolve(ink.slice(2), theme);
          assert.ok(
            ratio(fg, bg) >= 4.5,
            `${ink} on ${surface} in ${theme}: ${ratio(fg, bg).toFixed(2)}:1`,
          );
        }
      }
    }
  });

  test("status words use the text tokens, never the raw run ink", () => {
    const dot = read("StatusDot.svelte");
    assert.ok(
      block(dot, ".dot {").includes("var(--idle-text)"),
      "idle dot uses --idle-text",
    );
    assert.ok(
      block(dot, ".dot.run {").includes("var(--run-text)"),
      "running dot uses --run-text",
    );
    for (const file of readdirSync(join(root, "src"))) {
      if (!file.endsWith(".css") && !file.endsWith(".svelte")) continue;
      assert.doesNotMatch(
        read(file),
        /color:\s*var\(--run\)/,
        `${file} paints text with raw --run`,
      );
    }
  });

  test("primary controls share the Telegram button pair", () => {
    assert.match(
      read("App.svelte"),
      /class="action-btn ask-wait telegram-action"/,
    );
    assert.match(
      read("ParcelDetail.svelte"),
      /class="ask-open-btn telegram-action"/,
    );
    assert.match(
      read("InboxDetail.svelte"),
      /class="next-btn telegram-action"/,
    );
    for (const [file, selector] of [
      ["base.css", "button.telegram-action {"],
      ["MediaGallery.svelte", ".action-btn.primary {"],
    ]) {
      const rule = block(read(file), selector);
      assert.ok(rule.includes("var(--btn)"), `${file} fills from --btn`);
      assert.ok(
        rule.includes("var(--accent-ink)"),
        `${file} inks with --accent-ink`,
      );
    }
    for (const theme of ["dark", "light"]) {
      const fill = resolve("btn", theme);
      const ink = resolve("accent-ink", theme);
      assert.ok(
        ratio(ink, fill) >= 4.5,
        `button ink on fill in ${theme}: ${ratio(ink, fill).toFixed(2)}:1`,
      );
    }
  });

  test("tabs sit after the content in DOM, above it with refresh and help on wide screens", () => {
    const app = read("App.svelte");
    const nav = app.indexOf('<nav class="tabbar"');
    assert.ok(nav >= 0, "tabbar exists");
    for (const mount of ['<main class="stage"', "<InboxView", "<LinesView"]) {
      assert.ok(
        nav > app.indexOf(mount),
        `tabbar follows ${mount} in DOM order`,
      );
    }
    const wide = app.slice(app.indexOf("@media (min-width: 821px)"));
    const order = (selector) => {
      const m = new RegExp(`${selector}\\s*{[^}]*?order:\\s*(-?\\d+)`).exec(
        wide,
      );
      assert.ok(m, `${selector} has a wide order`);
      return Number(m[1]);
    };
    assert.ok(order("\\.tabbar") < 0);
    const bar = app.slice(nav, app.indexOf("</nav>", nav));
    assert.equal(bar.match(/class="tab"/g).length, 3);
    assert.match(
      bar,
      /mini.parcels.*mini.inbox_title.*mini.lines.*freshness.*mini.keys_help/s,
    );
    assert.match(app, /\.tabbar\s*{[^}]*?order:\s*2\s*;/, "tabs stay bottom");
  });

  test("the closed status key exists in both catalogs", () => {
    for (const lang of ["en", "ru"]) {
      const catalog = JSON.parse(
        readFileSync(
          join(root, "..", "internal", "i18n", `${lang}.json`),
          "utf8",
        ),
      );
      assert.equal(typeof catalog["mini.status_closed"], "string");
      assert.ok(catalog["mini.status_closed"].length > 0, lang);
    }
  });
});
