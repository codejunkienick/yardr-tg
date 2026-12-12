import assert from "node:assert/strict";
import { after, before, describe, test } from "node:test";
import { createServer } from "vite";

describe("media compare and zoom helpers", () => {
  let vite;
  let media;

  before(async () => {
    vite = await createServer({
      root: new URL("..", import.meta.url).pathname,
      logLevel: "silent",
      server: { middlewareMode: true, hmr: false },
    });
    media = await vite.ssrLoadModule("/src/media.ts");
  });

  after(async () => {
    await vite?.close();
  });

  test("latestImagePair skips videos and returns chronological latest two", () => {
    const items = [
      { hash: "a", type: "image/png" },
      { hash: "b", type: "video/mp4" },
      { hash: "c", type: "image/webp" },
      { hash: "d", type: "image/jpeg" },
      { hash: "e", type: "video/mp4" },
    ];
    assert.deepEqual(media.latestImagePair(items), [2, 3]);
    assert.equal(media.latestImagePair([items[0], items[1]]), undefined);
  });

  test("mediaTag infers before/after/desktop/mobile tokens from filenames", () => {
    assert.equal(media.mediaTag("home-desktop-before.png"), "before");
    assert.equal(media.mediaTag("after_mobile.webp"), "after");
    assert.equal(media.mediaTag("shot-desktop-1440.png"), "desktop");
    assert.equal(media.mediaTag("view_mobile.jpg"), "mobile");
    assert.equal(media.mediaTag("screenshot-01.png"), undefined);
    assert.equal(media.mediaTag(""), undefined);
  });

  test("toggleCompareSelection picks two items and toggles off re-tap", () => {
    assert.deepEqual(media.toggleCompareSelection([], 1), { selected: [1] });
    assert.deepEqual(media.toggleCompareSelection([1], 1), { selected: [] });
    assert.deepEqual(media.toggleCompareSelection([1], 3), {
      selected: [],
      pair: [1, 3],
    });
  });

  test("zoom cycling and pan clamping", () => {
    assert.equal(media.nextZoomLevel(1), 2);
    assert.equal(media.nextZoomLevel(2), 3);
    assert.equal(media.nextZoomLevel(3), 1);
    assert.equal(media.clampZoom(0.4), 1);
    assert.equal(media.clampZoom(5), 3);
    assert.deepEqual(media.clampPan(40, -30, 1, 300, 400), { x: 0, y: 0 });
    assert.deepEqual(media.clampPan(250, -300, 2, 300, 400), {
      x: 150,
      y: -200,
    });
  });

  test("slider keyboard stepping and clamping", () => {
    assert.equal(media.stepSlider(50, "ArrowLeft"), 45);
    assert.equal(media.stepSlider(50, "ArrowRight", true), 60);
    assert.equal(media.stepSlider(2, "ArrowLeft"), 0);
    assert.equal(media.stepSlider(98, "ArrowRight"), 100);
    assert.equal(media.stepSlider(42, "Home"), 0);
    assert.equal(media.stepSlider(42, "End"), 100);
    assert.equal(media.stepSlider(42, "Escape"), undefined);
  });

  test("mediaNotePrefix and formatMediaNote tag image context", () => {
    const item = { name: "home-desktop.png", note_seq: 14 };
    assert.equal(
      media.mediaNotePrefix(item),
      "[media: home-desktop.png (note #14)]",
    );
    assert.equal(
      media.formatMediaNote(item, "  Spacing: tighten header  "),
      "[media: home-desktop.png (note #14)] Spacing: tighten header",
    );
    assert.equal(media.formatMediaNote(item, "   "), "");
    assert.equal(
      media.mediaNotePrefix({ name: "", note_seq: 7 }),
      "[media: note #7]",
    );
    assert.equal(
      media.mediaNotePrefix({ name: "shot.png", note_seq: 0 }),
      "[media: shot.png]",
    );
    assert.equal(
      media.maxMediaFeedbackLength(item),
      1200 - "[media: home-desktop.png (note #14)]".length - 1,
    );
  });

  test("compareClipPaths clips both layers to opposite sides", () => {
    assert.deepEqual(media.compareClipPaths(50), {
      before: "inset(0 50% 0 0)",
      after: "inset(0 0 0 50%)",
    });
    assert.deepEqual(media.compareClipPaths(0), {
      before: "inset(0 100% 0 0)",
      after: "inset(0 0 0 0%)",
    });
    assert.deepEqual(media.compareClipPaths(Number.NaN), {
      before: "inset(0 50% 0 0)",
      after: "inset(0 0 0 50%)",
    });
  });

  test("clampPan bounds by the contain-fit image box", () => {
    assert.deepEqual(media.clampPan(999, 999, 3, 390, 844), { x: 390, y: 844 });
    assert.deepEqual(
      media.clampPan(999, 999, 3, 390, 844, { width: 1920, height: 1080 }),
      { x: 390, y: 0 },
    );
    assert.deepEqual(
      media.clampPan(999, 999, 2, 300, 400, { width: 400, height: 400 }),
      { x: 150, y: 100 },
    );
    assert.deepEqual(
      media.clampPan(10, 10, 2, 300, 400, { width: 0, height: 9 }),
      { x: 10, y: 10 },
    );
  });

  test("anchorZoomPan keeps the anchor point under the cursor", () => {
    assert.deepEqual(media.anchorZoomPan(0, 0, 1, 2, 100, 60, 0, 0), {
      x: -100,
      y: -60,
    });
    assert.deepEqual(media.anchorZoomPan(-100, 0, 2, 3, 100, 0, 0, 0), {
      x: -200,
      y: 0,
    });
    assert.deepEqual(media.anchorZoomPan(5, 5, 0, 2, 9, 9, 0, 0), {
      x: 5,
      y: 5,
    });
    assert.deepEqual(media.anchorZoomPan(5, 5, 1, Number.NaN, 9, 9, 0, 0), {
      x: 5,
      y: 5,
    });
  });

  test("chip limit helpers count runes and clamp overflow", () => {
    const all = ["Spacing: ", "Contrast: "];
    assert.equal(media.runeLength("👍👍"), 2);
    assert.equal(media.clampRunes("abcdef", 4), "abcd");
    assert.equal(media.clampRunes("👍👍👍", 2), "👍👍");
    assert.equal(
      media.chipExceedsLimit("a".repeat(10), "Spacing: ", all, 12),
      true,
    );
    assert.equal(
      media.chipExceedsLimit("Spacing: hi", "Contrast: ", all, 12),
      false,
    );
  });

  test("applyFeedbackChip inserts, swaps, or prepends starter cleanly", () => {
    const all = ["Spacing: ", "Contrast: ", "Copy: ", "Looks good"];
    assert.equal(media.applyFeedbackChip("", "Spacing: ", all), "Spacing: ");
    assert.equal(
      media.applyFeedbackChip("Spacing: ", "Contrast: ", all),
      "Contrast: ",
    );
    assert.equal(
      media.applyFeedbackChip("Spacing: tighten gap", "Contrast: ", all),
      "Contrast: tighten gap",
    );
    assert.equal(
      media.applyFeedbackChip("tighten gap", "Spacing: ", all),
      "Spacing: tighten gap",
    );
    assert.equal(
      media.applyFeedbackChip("Looks good", "Looks good", all),
      "Looks good",
    );
  });

  test("keyboardInset computes visualViewport bottom offset safely", () => {
    assert.equal(media.keyboardInset(844, { height: 520, offsetTop: 0 }), 324);
    assert.equal(media.keyboardInset(844, { height: 520, offsetTop: 40 }), 284);
    assert.equal(media.keyboardInset(844, { height: 900, offsetTop: 0 }), 0);
    assert.equal(media.keyboardInset(844, null), 0);
    assert.equal(
      media.keyboardInset(Number.NaN, { height: 500, offsetTop: 0 }),
      0,
    );
  });
});
