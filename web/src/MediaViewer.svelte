<script lang="ts">
  import { onMount } from "svelte";
  import type { MediaItem, Translate } from "./api";
  import { clampPan, clampZoom, type MediaEntry, nextZoomLevel } from "./media";

  let {
    item,
    asset,
    index,
    count,
    tr,
    onClose,
    onStep,
  }: {
    item: MediaItem;
    asset: MediaEntry;
    index: number;
    count: number;
    tr: Translate;
    onClose: () => void;
    onStep: (step: number) => void;
  } = $props();

  let dialog: HTMLDialogElement;
  let stage: HTMLDivElement;

  let scale = $state(1);
  let panX = $state(0);
  let panY = $state(0);
  let interacting = $state(false);

  let swipeStart: Touch | undefined;
  let panTouch:
    | { id: number; x: number; y: number; panX: number; panY: number; moved: boolean }
    | undefined;
  let pinch:
    | { dist: number; scale: number; midX: number; midY: number; panX: number; panY: number }
    | undefined;
  let mousePan: { id: number; x: number; y: number; panX: number; panY: number } | undefined;
  let lastTap: { time: number; x: number; y: number } | undefined;
  let lastTouchZoomAt = 0;

  const isImage = $derived(typeof asset === "object" && !asset.video);
  const position = $derived(tr("mini.media_position", { current: index + 1, count }));
  const date = $derived(new Date(item.at));
  const metadata = $derived(
    [
      tr("mini.media_note", { seq: item.note_seq }),
      item.author,
      Number.isFinite(date.getTime()) ? date.toLocaleString(document.documentElement.lang) : "",
    ]
      .filter(Boolean)
      .join(" · "),
  );

  onMount(() => {
    dialog.showModal();
    return () => dialog.close();
  });

  $effect(() => {
    void item.hash;
    void index;
    resetZoom();
  });

  function resetZoom() {
    scale = 1;
    panX = 0;
    panY = 0;
    interacting = false;
    pinch = undefined;
    panTouch = undefined;
    mousePan = undefined;
  }

  function zoomTo(target: number, clientX?: number, clientY?: number) {
    const next = clampZoom(target);
    if (next <= 1) {
      resetZoom();
      return;
    }
    const rect = stage?.getBoundingClientRect();
    if (rect && rect.width > 0 && rect.height > 0 && clientX !== undefined && clientY !== undefined) {
      const cx = rect.left + rect.width / 2;
      const cy = rect.top + rect.height / 2;
      const ratio = next / scale;
      const nextPan = clampPan(
        (panX - (clientX - cx)) * ratio + (clientX - cx),
        (panY - (clientY - cy)) * ratio + (clientY - cy),
        next,
        rect.width,
        rect.height,
      );
      scale = next;
      panX = nextPan.x;
      panY = nextPan.y;
      return;
    }
    scale = next;
    if (rect) {
      const clamped = clampPan(panX, panY, next, rect.width, rect.height);
      panX = clamped.x;
      panY = clamped.y;
    }
  }

  function maybeDoubleTap(x: number, y: number) {
    const now = Date.now();
    if (lastTap && now - lastTap.time < 320 && Math.hypot(x - lastTap.x, y - lastTap.y) < 32) {
      lastTap = undefined;
      lastTouchZoomAt = now;
      zoomTo(nextZoomLevel(scale), x, y);
      return true;
    }
    lastTap = { time: now, x, y };
    return false;
  }

  function handleTouchStart(event: TouchEvent) {
    if (!(event.target instanceof Node) || !stage.contains(event.target)) return;
    if (isImage && event.touches.length === 2) {
      event.preventDefault();
      swipeStart = undefined;
      panTouch = undefined;
      lastTap = undefined;
      const [a, b] = [event.touches[0], event.touches[1]];
      pinch = {
        dist: Math.hypot(b.clientX - a.clientX, b.clientY - a.clientY) || 1,
        scale,
        midX: (a.clientX + b.clientX) / 2,
        midY: (a.clientY + b.clientY) / 2,
        panX,
        panY,
      };
      interacting = true;
      return;
    }
    if (event.touches.length !== 1) return;
    const touch = event.touches[0];
    if (isImage && scale > 1) {
      panTouch = {
        id: touch.identifier,
        x: touch.clientX,
        y: touch.clientY,
        panX,
        panY,
        moved: false,
      };
      swipeStart = undefined;
      interacting = true;
    } else {
      swipeStart = touch;
      panTouch = undefined;
    }
  }

  function handleTouchMove(event: TouchEvent) {
    if (pinch && isImage && event.touches.length === 2) {
      event.preventDefault();
      const [a, b] = [event.touches[0], event.touches[1]];
      const dist = Math.hypot(b.clientX - a.clientX, b.clientY - a.clientY);
      const nextScale = clampZoom(pinch.scale * (dist / pinch.dist));
      const midX = (a.clientX + b.clientX) / 2;
      const midY = (a.clientY + b.clientY) / 2;
      const rect = stage.getBoundingClientRect();
      const clamped = clampPan(
        pinch.panX + (midX - pinch.midX),
        pinch.panY + (midY - pinch.midY),
        nextScale,
        rect.width,
        rect.height,
      );
      scale = nextScale;
      panX = clamped.x;
      panY = clamped.y;
      return;
    }
    if (panTouch && event.touches.length === 1) {
      const touch = event.touches[0];
      if (touch.identifier !== panTouch.id) return;
      event.preventDefault();
      const dx = touch.clientX - panTouch.x;
      const dy = touch.clientY - panTouch.y;
      if (Math.hypot(dx, dy) > 6) panTouch.moved = true;
      const rect = stage.getBoundingClientRect();
      const clamped = clampPan(
        panTouch.panX + dx,
        panTouch.panY + dy,
        scale,
        rect.width,
        rect.height,
      );
      panX = clamped.x;
      panY = clamped.y;
    }
  }

  function handleTouchEnd(event: TouchEvent) {
    if (pinch) {
      if (event.touches.length < 2) {
        pinch = undefined;
        interacting = false;
        if (scale <= 1.05) resetZoom();
      }
      return;
    }
    const end = event.changedTouches[0];
    if (panTouch && end?.identifier === panTouch.id) {
      const moved = panTouch.moved;
      panTouch = undefined;
      interacting = false;
      if (!moved && isImage) maybeDoubleTap(end.clientX, end.clientY);
      return;
    }
    if (swipeStart && end?.identifier === swipeStart.identifier) {
      const x = end.clientX - swipeStart.clientX;
      const y = end.clientY - swipeStart.clientY;
      if (Math.abs(x) >= 45 && Math.abs(x) > Math.abs(y)) {
        lastTap = undefined;
        onStep(x > 0 ? -1 : 1);
      } else if (isImage && Math.hypot(x, y) < 12) {
        maybeDoubleTap(end.clientX, end.clientY);
      }
    }
    swipeStart = undefined;
  }

  function handleTouchCancel() {
    swipeStart = undefined;
    panTouch = undefined;
    pinch = undefined;
    interacting = false;
  }

  function handleDoubleClick(event: MouseEvent) {
    if (!isImage || Date.now() - lastTouchZoomAt < 400) return;
    zoomTo(nextZoomLevel(scale), event.clientX, event.clientY);
  }

  function handlePointerDown(event: PointerEvent) {
    if (!isImage || scale <= 1 || event.pointerType !== "mouse" || event.button !== 0) return;
    event.preventDefault();
    mousePan = { id: event.pointerId, x: event.clientX, y: event.clientY, panX, panY };
    interacting = true;
    (event.currentTarget as HTMLElement).setPointerCapture(event.pointerId);
  }

  function handlePointerMove(event: PointerEvent) {
    if (!mousePan || event.pointerId !== mousePan.id) return;
    const rect = stage.getBoundingClientRect();
    const clamped = clampPan(
      mousePan.panX + (event.clientX - mousePan.x),
      mousePan.panY + (event.clientY - mousePan.y),
      scale,
      rect.width,
      rect.height,
    );
    panX = clamped.x;
    panY = clamped.y;
  }

  function handlePointerUp(event: PointerEvent) {
    if (!mousePan || event.pointerId !== mousePan.id) return;
    mousePan = undefined;
    interacting = false;
    const target = event.currentTarget as HTMLElement;
    if (target.hasPointerCapture(event.pointerId)) {
      target.releasePointerCapture(event.pointerId);
    }
  }

  function moveWithKey(event: KeyboardEvent) {
    if (event.target instanceof HTMLVideoElement) return;
    if (event.key === "0" && scale > 1) {
      event.preventDefault();
      resetZoom();
      return;
    }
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

<dialog
  bind:this={dialog}
  aria-label={tr("mini.media_viewer")}
  oncancel={(event) => {
    event.preventDefault();
    onClose();
  }}
  onkeydown={moveWithKey}
  ontouchstart={handleTouchStart}
  ontouchmove={handleTouchMove}
  ontouchend={handleTouchEnd}
  ontouchcancel={handleTouchCancel}
>
  <header>
    <span aria-live="polite">{position}</span>
    <div class="header-actions">
      {#if isImage && scale > 1}
        <button type="button" class="reset-btn" onclick={resetZoom}>
          {tr("mini.media_zoom_reset")} ({scale.toFixed(1).replace(/\.0$/, "")}×)
        </button>
      {/if}
      <button type="button" aria-label={tr("mini.media_close")} onclick={onClose}>×</button>
    </div>
  </header>

  <!-- svelte-ignore a11y_no_static_element_interactions (zoom/pan gesture surface; keyboard reset and arrows live on dialog) -->
  <!-- biome-ignore lint/a11y/noStaticElementInteractions: zoom/pan gesture surface; keyboard reset and arrows live on dialog -->
  <div
    class="stage"
    class:zoomed={isImage && scale > 1}
    class:interacting
    bind:this={stage}
    ondblclick={handleDoubleClick}
    onpointerdown={handlePointerDown}
    onpointermove={handlePointerMove}
    onpointerup={handlePointerUp}
    onpointercancel={handlePointerUp}
  >
    {#if typeof asset === "object"}
      {#key asset.url}
        {#if asset.video}
          <!-- svelte-ignore a11y_media_has_caption (attachments have no caption track) -->
          <!-- biome-ignore lint/a11y/useMediaCaption: attachments have no caption track -->
          <video
            {@attach releaseVideo}
            src={asset.url}
            aria-label={item.name || position}
            preload="metadata"
            controls
            playsinline
          ></video>
        {:else}
          <img
            src={asset.url}
            alt={item.name || position}
            draggable="false"
            style:transform={scale > 1 ? `translate3d(${panX}px, ${panY}px, 0) scale(${scale})` : undefined}
          />
        {/if}
      {/key}
    {:else}
      <span role="status">{tr(asset === "failed" ? "mini.media_unavailable" : "mini.loading")}</span>
    {/if}
  </div>

  <footer>
    <button
      type="button"
      disabled={index === 0}
      aria-label={tr("mini.media_previous")}
      onclick={() => onStep(-1)}
    >
      ‹
    </button>
    <div class="caption">
      {#if item.name}<strong>{item.name}</strong>{/if}
      <small>{metadata}</small>
    </div>
    <button
      type="button"
      disabled={index === count - 1}
      aria-label={tr("mini.media_next")}
      onclick={() => onStep(1)}
    >
      ›
    </button>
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
    padding: env(safe-area-inset-top) env(safe-area-inset-right)
      env(safe-area-inset-bottom) env(safe-area-inset-left);
    border: 0;
    background: #0c0d10;
    color: #f0f1f4;
    overscroll-behavior: contain;
  }

  dialog[open] {
    display: grid;
    grid-template-rows: auto minmax(0, 1fr) auto;
  }

  header,
  footer {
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

  .header-actions {
    display: flex;
    align-items: center;
    gap: 8px;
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

  .reset-btn {
    padding: 0 11px;
    font: 600 12px var(--mono);
  }

  button:disabled {
    opacity: 0.38;
  }

  .stage {
    display: grid;
    place-items: center;
    overflow: hidden;
    touch-action: pan-y;
    user-select: none;
  }

  .stage.zoomed {
    touch-action: none;
    cursor: grab;
  }

  .stage.zoomed.interacting {
    cursor: grabbing;
  }

  img,
  video {
    width: 100%;
    height: 100%;
    object-fit: contain;
  }

  img {
    transform-origin: center center;
    will-change: transform;
  }

  @media (prefers-reduced-motion: no-preference) {
    .stage:not(.interacting) img {
      transition: transform 160ms ease-out;
    }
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
