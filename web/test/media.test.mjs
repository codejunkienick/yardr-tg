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
});
