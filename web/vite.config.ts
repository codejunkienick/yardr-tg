import { fileURLToPath } from "node:url";
import { svelte } from "@sveltejs/vite-plugin-svelte";
import { defineConfig } from "vite";
import { viteSingleFile } from "vite-plugin-singlefile";
import english from "../internal/i18n/en.json" with { type: "json" };

const launchStrings = {
  "mini.title": english["mini.title"],
  "mini.open_telegram": english["mini.open_telegram"],
  "mini.unavailable": english["mini.unavailable"],
};

export default defineConfig({
  plugins: [
    {
      name: "mini-launch-strings",
      transformIndexHtml(html) {
        for (const [key, value] of Object.entries(launchStrings)) {
          const escaped = value
            .replaceAll("&", "&amp;")
            .replaceAll("<", "&lt;")
            .replaceAll('"', "&quot;");
          html = html.replaceAll(`{{${key}}}`, () => escaped);
        }
        return html;
      },
    },
    svelte(),
    viteSingleFile(),
  ],
  build: {
    outDir: fileURLToPath(new URL("../internal/mini/assets/", import.meta.url)),
    emptyOutDir: false,
    modulePreload: false,
  },
});
