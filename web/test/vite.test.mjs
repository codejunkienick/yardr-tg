import assert from "node:assert/strict";
import { describe, test } from "node:test";
import { withVite } from "./vite.mjs";

describe("Vite SSR", () => {
  const caches = new Set();
  const recordCache = (vite) => caches.add(vite.config.cacheDir);
  withVite(recordCache);
  withVite(recordCache);

  test("live servers have separate optimizer caches", () => {
    assert.equal(caches.size, 2);
  });
});
