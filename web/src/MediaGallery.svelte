<script lang="ts">
  import { onMount } from "svelte";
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
  const request = new AbortController();
  let grid: HTMLDivElement;
  const selected = $derived(index === undefined ? undefined : items[index]);

  async function load(hash: string) {
    if (request.signal.aborted || assets.has(hash)) return;
    assets.set(hash, "loading");
    try {
      const blob = await loadMedia(bead, hash, request.signal);
      if (!request.signal.aborted) {
        assets.set(hash, { url: URL.createObjectURL(blob), video: blob.type === "video/mp4" });
      }
    } catch {
      if (!request.signal.aborted) assets.set(hash, "failed");
    }
  }

  // Re-observes whenever the item list changes so refreshed tiles still load.
  $effect(() => {
    void items;
    const observer = new IntersectionObserver((entries) => {
      for (const entry of entries) {
        if (!entry.isIntersecting) continue;
        observer.unobserve(entry.target);
        const hash = (entry.target as HTMLButtonElement).dataset.hash;
        if (hash) void load(hash);
      }
    });
    for (const tile of grid.querySelectorAll("button")) observer.observe(tile);
    return () => observer.disconnect();
  });

  onMount(() => {
    return () => {
      request.abort();
      for (const asset of assets.values()) {
        if (typeof asset === "object") URL.revokeObjectURL(asset.url);
      }
    };
  });

  $effect(() => {
    if (selected) void load(selected.hash);
  });
</script>

<section aria-labelledby="media-heading">
  <h3 id="media-heading">{tr("mini.media_count", { count: items.length })}</h3>
  <div class="grid" bind:this={grid}>
    {#each items as item, i}
      {@const asset = assets.get(item.hash)}
      <button class="tile" type="button" data-hash={item.hash}
        aria-label={item.name || tr("mini.media_position", { current: i + 1, count: items.length })}
        onclick={() => { index = i; }}>
        {#if typeof asset === "object"}
          {#if asset.video}
            <video aria-hidden="true" src={`${asset.url}#t=0.1`} preload="metadata" muted playsinline></video>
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
