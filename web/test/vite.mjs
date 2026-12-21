import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { after, before } from "node:test";
import { fileURLToPath } from "node:url";
import { createServer } from "vite";

export function withVite(load) {
  let cacheDir;
  let vite;

  before(async () => {
    // Parallel optimizers rename deps_ssr on startup, so each needs its own cache.
    cacheDir = await mkdtemp(join(tmpdir(), "yardr-tg-vite-"));
    vite = await createServer({
      root: fileURLToPath(new URL("..", import.meta.url)),
      cacheDir,
      logLevel: "silent",
      server: { middlewareMode: true, hmr: false },
    });
    await load(vite);
  });

  after(async () => {
    try {
      await vite?.close();
    } finally {
      if (cacheDir) await rm(cacheDir, { recursive: true, force: true });
    }
  });
}
