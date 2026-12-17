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
    remapSelection,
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
  let section: HTMLElement;
  let opener: HTMLElement | undefined;
  let openerIndex = -1;
  let wasOpen = false;
  let prevItems: MediaItem[] = [];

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

  // The clicked element, not activeElement: Safari does not focus buttons on click.
  function remember(event: Event, i = -1) {
    opener = event.currentTarget instanceof HTMLElement ? event.currentTarget : undefined;
    openerIndex = i;
  }

  function onTileClick(event: Event, i: number, isImage: boolean) {
    if (!comparing) {
      const item = items[i];
      if (!item) return;
      if (assets.get(item.hash) === "failed") {
        void load(item.hash, item.type, true);
        return;
      }
      remember(event, i);
      void load(item.hash, item.type, true);
      index = i;
      return;
    }
    if (!isImage) return;
    const next = toggleCompareSelection(compareSelected, i);
    compareSelected = next.selected;
    if (next.pair) {
      comparePair = next.pair;
      comparing = false;
      remember(event, i);
    }
  }

  function startCompareMode(event: Event) {
    remember(event);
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
    const before = prevItems;
    prevItems = items;
    untrack(() => {
      if (openerIndex >= 0 && before !== items) {
        openerIndex = remapSelection([openerIndex], before, items, () => true)[0] ?? -1;
      }
      if (compareSelected.length === 0) return;
      compareSelected = remapSelection(compareSelected, before, items, (i) =>
        isImageItem(items[i], assets.get(items[i].hash)),
      );
    });
  });

  // Too few images left to compare: leave selection mode instead of trapping the user.
  $effect(() => {
    if (comparing && !latestPair) cancelCompareMode();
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

  // Viewer or comparison closed (button, Esc or Telegram Back): return focus to the opener.
  $effect(() => {
    const open = selected !== undefined || compareItems !== undefined;
    if (wasOpen && !open) {
      queueMicrotask(() => {
        const target = opener?.isConnected
          ? opener
          : (grid?.querySelector<HTMLElement>(`[data-i="${openerIndex}"]`) ??
            section?.querySelector<HTMLElement>(".action-btn, .tile"));
        target?.focus();
      });
    }
    wasOpen = open;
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

<section aria-labelledby="media-heading" bind:this={section}>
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
            class="action-btn primary"
            onclick={(event) => {
              remember(event);
              comparePair = latestPair;
            }}
          >
            {tr("mini.media_compare_latest")}
          </button>
          <button type="button" class="action-btn" onclick={startCompareMode}>
            {tr("mini.media_select_two")}
          </button>
        {/if}
      </div>
    {/if}
  </div>

  {#if comparing}
    <p class="pick-hint" aria-live="polite">
      {tr("mini.media_pick_two")} · {tr("mini.media_picked", { count: compareSelected.length })}
    </p>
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
        data-i={i}
        disabled={comparing && !isImage}
        aria-pressed={comparing ? pickIndex >= 0 : undefined}
        aria-label={[tr("mini.media_position", { current: i + 1, count: items.length }), item.name,
          asset === "failed" && !comparing && tr("mini.retry")].filter(Boolean).join(" · ")}
        onclick={(event) => onTileClick(event, i, isImage)}
      >
        <span class="thumb">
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
          <span class="state">{tr("mini.media_unavailable")}{#if !comparing} · ↻ {tr("mini.retry")}{/if}</span>
        {:else}
          <span class="state">{tr("mini.loading")}</span>
        {/if}
        {#if tag && typeof asset === "object" && !asset.video}
          <span class="tag-pill" aria-hidden="true">{tag}</span>
        {/if}
        {#if pickIndex >= 0}
          <span class="pick-badge" aria-hidden="true">{pickIndex + 1}</span>
        {/if}
        </span>
        <span class="name" aria-hidden="true">{item.name || tr("mini.media_note", { seq: item.note_seq })}</span>
      </button>
    {/each}
  </div>
</section>

{#if selected && index !== undefined}
  <MediaViewer
    item={selected}
    retry={() => { if (selected) void load(selected.hash, selected.type, true); }}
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
    retry={() => {
      for (const item of compareItems ?? []) void load(item.hash, item.type, true);
    }}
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
    padding: 16px;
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
    font: 600 1.125rem var(--sans);
  }

  .actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 6px 16px;
  }

  .action-btn.primary {
    border-color: transparent;
    background: var(--btn);
    color: var(--accent-ink);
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
    font: 600 .875rem/1.4 var(--sans);
    max-width: 100%;
    cursor: pointer;
  }

  .pick-hint {
    margin: 0 0 8px;
    color: var(--text-2);
    font-size: 1rem;
  }

  .grid {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(min(100%, 8rem), 1fr));
    gap: 12px;
  }

  .tile {
    display: grid;
    grid-template-rows: auto auto;
    align-content: start;
    gap: 4px;
    min-width: var(--ctl);
    cursor: pointer;
    min-height: 44px;
    padding: 3px;
    border: 1px solid var(--border-dim);
    border-radius: 8px;
    background: var(--bg);
    color: var(--text-2);
    font: .875rem/1.5 var(--sans);
    text-align: left;
  }

  .thumb {
    position: relative;
    display: grid;
    place-items: center;
    width: 100%;
    aspect-ratio: 4 / 3;
    overflow: hidden;
    border-radius: 6px;
    background: var(--surface-2);
    text-align: center;
  }

  .state {
    padding: 8px;
    line-height: 1.4;
  }

  .name {
    padding: 0 2px 2px;
    color: var(--text);
    font: 500 .875rem/1.5 var(--sans);
    overflow-wrap: anywhere;
  }

  .tile.picked {
    border-color: var(--focus-ring);
    box-shadow: 0 0 0 1px var(--focus-ring);
  }

  .tile.dimmed {
    cursor: default;
    border-style: dashed;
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
    font: 600 .8125rem var(--mono);
    pointer-events: none;
  }

  .pick-badge {
    position: absolute;
    top: 4px;
    right: 4px;
    display: grid;
    place-items: center;
    width: 24px;
    height: 24px;
    border-radius: 999px;
    background: var(--btn);
    color: var(--accent-ink);
    font: 700 .875rem/1 var(--mono);
    pointer-events: none;
  }
</style>
