<script lang="ts">
  import { onDestroy, untrack } from "svelte";
  import { SvelteMap } from "svelte/reactivity";
  import type { MediaItem, Translate } from "./api";
  import MediaCompare from "./MediaCompare.svelte";
  import MediaViewer from "./MediaViewer.svelte";
  import {
    isImageItem,
    latestImagePair,
    type MediaAsset,
    mediaTag,
    toggleCompareSelection,
  } from "./media";

  let {
    bead,
    items,
    tr,
    loadMedia,
    addNote,
    writing = false,
    index = $bindable(),
    comparePair = $bindable(),
    noteOpen = $bindable(false),
  }: {
    bead: string;
    items: MediaItem[];
    tr: Translate;
    loadMedia: (bead: string, hash: string, signal: AbortSignal) => Promise<Blob>;
    addNote?: (text: string) => Promise<boolean>;
    writing?: boolean;
    index: number | undefined;
    comparePair: [number, number] | undefined;
    noteOpen?: boolean;
  } = $props();

  const assets = new SvelteMap<string, MediaAsset | "loading" | "failed">();
  let controller = new AbortController();
  let activeBead = "";
  let grid: HTMLDivElement;

  let comparing = $state(false);
  let compareSelected = $state<number[]>([]);

  const selected = $derived(index === undefined ? undefined : items[index]);
  const latestPair = $derived(latestImagePair(items, assets));
  const compareItems = $derived(
    comparePair && items[comparePair[0]] && items[comparePair[1]]
      ? ([items[comparePair[0]], items[comparePair[1]]] as const)
      : undefined,
  );

  function revokeAsset(entry: MediaAsset | "loading" | "failed" | undefined) {
    if (typeof entry === "object") URL.revokeObjectURL(entry.url);
  }

  function clearAssets() {
    controller.abort();
    for (const entry of assets.values()) revokeAsset(entry);
    assets.clear();
  }

  async function load(hash: string, expectedType = "", retry = false) {
    const req = controller;
    if (req.signal.aborted) return;
    const current = untrack(() => assets.get(hash));
    if (current !== undefined && (!retry || current !== "failed")) return;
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

  function onTileClick(i: number, isImage: boolean) {
    if (!comparing) {
      const item = items[i];
      if (item) void load(item.hash, item.type, true);
      index = i;
      return;
    }
    if (!isImage) return;
    const next = toggleCompareSelection(compareSelected, i);
    compareSelected = next.selected;
    if (next.pair) {
      comparePair = next.pair;
      comparing = false;
    }
  }

  function startCompareMode() {
    comparing = true;
    compareSelected = [];
  }

  function cancelCompareMode() {
    comparing = false;
    compareSelected = [];
  }

  // Reset cache when switching beads, and prune/revoke URLs for removed items.
  $effect(() => {
    const currentBead = bead;
    if (activeBead && activeBead !== currentBead) {
      clearAssets();
      controller = new AbortController();
      comparing = false;
      compareSelected = [];
      comparePair = undefined;
      noteOpen = false;
    }
    activeBead = currentBead;
    const valid = new Set(items.map((item) => item.hash));
    for (const [hash, entry] of [...assets.entries()]) {
      if (!valid.has(hash)) {
        revokeAsset(entry);
        assets.delete(hash);
      }
    }
    if (comparePair && (!items[comparePair[0]] || !items[comparePair[1]])) {
      comparePair = undefined;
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
    if (selected) void load(selected.hash, selected.type, true);
  });

  $effect(() => {
    if (!compareItems) return;
    void load(compareItems[0].hash, compareItems[0].type, true);
    void load(compareItems[1].hash, compareItems[1].type, true);
  });
</script>

<section aria-labelledby="media-heading">
  <div class="heading-row">
    <h3 id="media-heading">{tr("mini.media_count", { count: items.length })}</h3>
    {#if latestPair}
      <div class="actions">
        {#if comparing}
          <button type="button" class="action-btn" onclick={cancelCompareMode}>
            {tr("mini.cancel_action")}
          </button>
        {:else}
          <button
            type="button"
            class="action-btn"
            onclick={() => {
              comparePair = latestPair;
            }}
          >
            {tr("mini.media_compare_latest")}
          </button>
          <button type="button" class="action-btn" onclick={startCompareMode}>
            {tr("mini.media_compare")}
          </button>
        {/if}
      </div>
    {/if}
  </div>

  {#if comparing}
    <p class="pick-hint" aria-live="polite">{tr("mini.media_pick_two")}</p>
  {/if}

  <div class="grid" bind:this={grid}>
    {#each items as item, i (`${item.note_seq}:${item.hash}:${i}`)}
      {@const asset = assets.get(item.hash)}
      {@const isImage = isImageItem(item, asset)}
      {@const tag = mediaTag(item.name)}
      {@const pickIndex = compareSelected.indexOf(i)}
      <button
        class="tile"
        class:picked={pickIndex >= 0}
        class:dimmed={comparing && !isImage}
        type="button"
        data-hash={item.hash}
        disabled={comparing && !isImage}
        aria-pressed={comparing ? pickIndex >= 0 : undefined}
        aria-label={item.name || tr("mini.media_position", { current: i + 1, count: items.length })}
        onclick={() => onTileClick(i, isImage)}
      >
        {#if typeof asset === "object"}
          {#if asset.video}
            <video
              aria-hidden="true"
              src={asset.url}
              preload="metadata"
              muted
              playsinline
              onloadedmetadata={seekPreview}
            ></video>
            <span class="play" aria-hidden="true">▶</span>
          {:else}
            <img src={asset.url} alt="" />
          {/if}
        {:else if asset === "failed"}
          <span>{tr("mini.media_unavailable")}</span>
        {:else}
          <span>{tr("mini.loading")}</span>
        {/if}
        {#if tag}
          <span class="tag-pill" aria-hidden="true">{tag}</span>
        {/if}
        {#if pickIndex >= 0}
          <span class="pick-badge" aria-hidden="true">{pickIndex + 1}</span>
        {/if}
      </button>
    {/each}
  </div>
</section>

{#if selected && index !== undefined}
  <MediaViewer
    item={selected}
    asset={assets.get(selected.hash)}
    {index}
    count={items.length}
    {tr}
    {addNote}
    {writing}
    bind:noteOpen
    onClose={() => {
      noteOpen = false;
      index = undefined;
    }}
    onStep={(step) => {
      if (index !== undefined) index = Math.min(items.length - 1, Math.max(0, index + step));
    }}
  />
{/if}

{#if compareItems}
  <MediaCompare
    beforeItem={compareItems[0]}
    afterItem={compareItems[1]}
    beforeAsset={assets.get(compareItems[0].hash)}
    afterAsset={assets.get(compareItems[1].hash)}
    {tr}
    onClose={() => {
      comparePair = undefined;
    }}
  />
{/if}

<style>
  section {
    background: var(--surface);
    border: 1px solid var(--border-dim);
    border-radius: 11px;
    padding: 11px 12px 12px;
  }

  .heading-row {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    margin-bottom: 9px;
  }

  h3 {
    margin: 0;
    color: var(--text);
    font: 600 12px var(--mono);
  }

  .actions {
    display: flex;
    align-items: center;
    gap: 6px;
  }

  .action-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    min-height: 44px;
    padding: 8px 10px;
    border: 1px solid var(--border);
    border-radius: 6px;
    background: var(--surface-2);
    color: var(--text);
    font: 500 11.5px var(--sans);
    white-space: nowrap;
  }

  .pick-hint {
    margin: 0 0 8px;
    color: var(--text-2);
    font-size: 12px;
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

  .tile.picked {
    border-color: var(--focus-ring);
    box-shadow: 0 0 0 1px var(--focus-ring);
  }

  .tile.dimmed {
    opacity: 0.4;
  }

  img,
  video {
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

  .tag-pill {
    position: absolute;
    left: 4px;
    bottom: 4px;
    max-width: calc(100% - 8px);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    padding: 2px 5px;
    border-radius: 4px;
    background: #0c0d10cc;
    color: #f0f1f4;
    font: 600 9.5px var(--mono);
    pointer-events: none;
  }

  .pick-badge {
    position: absolute;
    top: 4px;
    right: 4px;
    display: grid;
    place-items: center;
    width: 20px;
    height: 20px;
    border-radius: 999px;
    background: var(--focus-ring);
    color: #0c0d10;
    font: 700 11px/1 var(--mono);
    pointer-events: none;
  }
</style>
