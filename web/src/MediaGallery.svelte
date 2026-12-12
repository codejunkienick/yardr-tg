<script lang="ts">
  import { onDestroy } from "svelte";
  import { SvelteMap } from "svelte/reactivity";
  import type { MediaItem, Translate } from "./api";
  import MediaViewer from "./MediaViewer.svelte";

  let { bead, items, tr, loadMedia, index = $bindable() }: {
    bead: string;
    items: MediaItem[];
    tr: Translate;
    loadMedia: (bead: string, hash: string, signal: AbortSignal) => Promise<Blob>;
    index: number | undefined;
  } = $props();

  type Asset = { url: string; video: boolean };
  const assets = new SvelteMap<string, Asset | "loading" | "failed">();
  let controller = new AbortController();
  let activeBead = "";
  let grid: HTMLDivElement;
  const selected = $derived(index === undefined ? undefined : items[index]);

  function revokeAsset(entry: Asset | "loading" | "failed" | undefined) {
    if (typeof entry === "object") URL.revokeObjectURL(entry.url);
  }

  function clearAssets() {
    controller.abort();
    for (const entry of assets.values()) revokeAsset(entry);
    assets.clear();
  }

  async function load(hash: string, expectedType = "") {
    const req = controller;
    if (req.signal.aborted || assets.has(hash)) return;
    assets.set(hash, "loading");
    try {
      const raw = await loadMedia(bead, hash, req.signal);
      if (req.signal.aborted || !items.some((item) => item.hash === hash)) return;
      const mime = raw.type && raw.type !== "application/octet-stream" ? raw.type : expectedType;
      const blob = mime && raw.type !== mime ? new Blob([raw], { type: mime }) : raw;
      revokeAsset(assets.get(hash));
      assets.set(hash, {
        url: URL.createObjectURL(blob),
        video: mime.startsWith("video/"),
      });
    } catch {
      if (!req.signal.aborted && items.some((item) => item.hash === hash)) {
        assets.set(hash, "failed");
      }
    }
  }

  function seekPreview(event: Event) {
    const video = event.currentTarget as HTMLVideoElement;
    if (Number.isFinite(video.duration) && video.duration > 0.1 && video.currentTime === 0) {
      try {
        video.currentTime = 0.1;
      } catch {
        // Ignore seek errors on unbuffered streams; first frame still renders.
      }
    }
  }

  // Reset cache when switching beads, and prune/revoke URLs for removed items.
  $effect(() => {
    const currentBead = bead;
    if (activeBead && activeBead !== currentBead) {
      clearAssets();
      controller = new AbortController();
    }
    activeBead = currentBead;
    const valid = new Set(items.map((item) => item.hash));
    for (const [hash, entry] of [...assets.entries()]) {
      if (!valid.has(hash)) {
        revokeAsset(entry);
        assets.delete(hash);
      }
    }
  });

  // Re-observes whenever the item list changes so refreshed tiles still load.
  $effect(() => {
    const currentItems = items;
    const types = new Map(currentItems.map((item) => [item.hash, item.type]));
    const observer = new IntersectionObserver((entries) => {
      for (const entry of entries) {
        if (!entry.isIntersecting) continue;
        observer.unobserve(entry.target);
        const hash = (entry.target as HTMLButtonElement).dataset.hash;
        if (hash) void load(hash, types.get(hash) ?? "");
      }
    });
    for (const tile of grid.querySelectorAll("button")) observer.observe(tile);
    return () => observer.disconnect();
  });

  onDestroy(() => {
    clearAssets();
  });

  $effect(() => {
    if (selected) void load(selected.hash, selected.type);
  });
</script>

<section aria-labelledby="media-heading">
  <h3 id="media-heading">{tr("mini.media_count", { count: items.length })}</h3>
  <div class="grid" bind:this={grid}>
    {#each items as item, i (`${item.note_seq}:${item.hash}:${i}`)}
      {@const asset = assets.get(item.hash)}
      <button class="tile" type="button" data-hash={item.hash}
        aria-label={item.name || tr("mini.media_position", { current: i + 1, count: items.length })}
        onclick={() => { index = i; }}>
        {#if typeof asset === "object"}
          {#if asset.video}
            <video aria-hidden="true" src={asset.url} preload="metadata" muted playsinline onloadedmetadata={seekPreview}></video>
            <span class="play" aria-hidden="true">▶</span>
          {:else}
            <img src={asset.url} alt="" />
          {/if}
        {:else if asset === "failed"}
          <span>{tr("mini.media_unavailable")}</span>
        {:else}
          <span>{tr("mini.loading")}</span>
        {/if}
      </button>
    {/each}
  </div>
</section>

{#if selected && index !== undefined}
  <MediaViewer item={selected} asset={assets.get(selected.hash)} {index} count={items.length} {tr}
    onClose={() => { index = undefined; }} onStep={(step) => {
      if (index !== undefined) index = Math.min(items.length - 1, Math.max(0, index + step));
    }} />
{/if}

<style>
  section {
    background: var(--surface);
    border: 1px solid var(--border-dim);
    border-radius: 11px;
    padding: 11px 12px 12px;
  }

  h3 {
    margin: 0 0 9px;
    color: var(--text);
    font: 600 12px var(--mono);
  }

  .grid {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 6px;
  }

  .tile {
    position: relative;
    display: grid;
    place-items: center;
    aspect-ratio: 1;
    overflow: hidden;
    padding: 0;
    border: 1px solid var(--border-dim);
    border-radius: 7px;
    background: var(--bg);
    color: var(--text-2);
    font-size: 11px;
  }

  img, video {
    position: absolute;
    inset: 0;
    width: 100%;
    height: 100%;
    object-fit: cover;
    pointer-events: none;
  }

  .play {
    position: absolute;
    right: 5px;
    bottom: 5px;
    padding: 4px 6px;
    border-radius: 5px;
    background: #111d;
    color: white;
  }
</style>
