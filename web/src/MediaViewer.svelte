<script lang="ts">
  import { onMount } from "svelte";
  import type { MediaItem, Translate } from "./api";

  let { item, asset, index, count, tr, onClose, onStep }: {
    item: MediaItem;
    asset: { url: string; video: boolean } | "loading" | "failed" | undefined;
    index: number;
    count: number;
    tr: Translate;
    onClose: () => void;
    onStep: (step: number) => void;
  } = $props();

  let dialog: HTMLDialogElement;
  let stage: HTMLDivElement;
  let start: Touch | undefined;
  const position = $derived(tr("mini.media_position", { current: index + 1, count }));
  const date = $derived(new Date(item.at));
  const metadata = $derived([
    tr("mini.media_note", { seq: item.note_seq }),
    item.author,
    Number.isFinite(date.getTime()) ? date.toLocaleString(document.documentElement.lang) : "",
  ].filter(Boolean).join(" · "));

  onMount(() => {
    dialog.showModal();
    return () => dialog.close();
  });

  function startSwipe(event: TouchEvent) {
    start = event.touches.length === 1 && event.target instanceof Node && stage.contains(event.target)
      ? event.touches[0] : undefined;
  }

  function swipe(event: TouchEvent) {
    const end = event.changedTouches[0];
    if (start && end?.identifier === start.identifier) {
      const x = end.clientX - start.clientX;
      const y = end.clientY - start.clientY;
      if (Math.abs(x) >= 45 && Math.abs(x) > Math.abs(y)) onStep(x > 0 ? -1 : 1);
    }
    start = undefined;
  }

  function moveWithKey(event: KeyboardEvent) {
    if (event.target instanceof HTMLVideoElement) return;
    if (event.key !== "ArrowLeft" && event.key !== "ArrowRight") return;
    event.preventDefault();
    onStep(event.key === "ArrowLeft" ? -1 : 1);
  }
  function releaseVideo(node: HTMLVideoElement) {
    return () => {
      node.pause();
      node.removeAttribute("src");
      node.load();
    };
  }
</script>

<dialog bind:this={dialog} aria-label={tr("mini.media_viewer")}
  oncancel={(event) => { event.preventDefault(); onClose(); }} onkeydown={moveWithKey}
  ontouchstart={startSwipe} ontouchend={swipe} ontouchcancel={() => { start = undefined; }}>
  <header>
    <span aria-live="polite">{position}</span>
    <button type="button" aria-label={tr("mini.media_close")} onclick={onClose}>×</button>
  </header>

  <div class="stage" bind:this={stage}>
    {#if typeof asset === "object"}
      {#key asset.url}
        {#if asset.video}
          <!-- svelte-ignore a11y_media_has_caption (attachments have no caption track) -->
          <!-- biome-ignore lint/a11y/useMediaCaption: attachments have no caption track -->
          <video {@attach releaseVideo} src={asset.url} aria-label={item.name || position} preload="metadata" controls playsinline></video>
        {:else}
          <img src={asset.url} alt={item.name || position} />
        {/if}
      {/key}
    {:else}
      <span role="status">{tr(asset === "failed" ? "mini.media_unavailable" : "mini.loading")}</span>
    {/if}
  </div>

  <footer>
    <button type="button" disabled={index === 0} aria-label={tr("mini.media_previous")} onclick={() => onStep(-1)}>‹</button>
    <div class="caption">
      {#if item.name}<strong>{item.name}</strong>{/if}
      <small>{metadata}</small>
    </div>
    <button type="button" disabled={index === count - 1} aria-label={tr("mini.media_next")} onclick={() => onStep(1)}>›</button>
  </footer>
</dialog>

<style>
  dialog {
    position: fixed;
    inset: 0;
    width: 100%;
    height: 100%;
    max-width: none;
    max-height: none;
    margin: 0;
    padding: env(safe-area-inset-top) env(safe-area-inset-right) env(safe-area-inset-bottom) env(safe-area-inset-left);
    border: 0;
    background: #0c0d10;
    color: #f0f1f4;
    overscroll-behavior: contain;
  }

  dialog[open] {
    display: grid;
    grid-template-rows: auto minmax(0, 1fr) auto;
  }

  header, footer {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    padding: 10px 12px;
    background: #16181d;
  }

  header {
    font: 12px var(--mono);
    color: #b9bdc8;
  }

  button {
    flex: none;
    min-width: 44px;
    min-height: 44px;
    border: 1px solid #3b3f49;
    border-radius: 8px;
    background: #23262e;
    color: #f0f1f4;
    font: 24px/1 var(--sans);
  }

  button:disabled {
    opacity: 0.38;
  }

  .stage {
    display: grid;
    place-items: center;
    overflow: hidden;
    touch-action: pan-y;
  }

  img, video {
    width: 100%;
    height: 100%;
    object-fit: contain;
  }

  .caption {
    display: grid;
    gap: 4px;
    text-align: center;
    overflow-wrap: anywhere;
  }

  small {
    color: #b9bdc8;
  }
</style>
