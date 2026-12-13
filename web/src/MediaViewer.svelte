<script lang="ts">
  import { onMount } from "svelte";
  import type { MediaItem, Translate } from "./api";
  import {
    anchorZoomPan,
    applyFeedbackChip,
    chipExceedsLimit,
    clampPan,
    clampRunes,
    clampZoom,
    formatMediaNote,
    type ImageSize,
    keyboardInset,
    type MediaEntry,
    maxMediaFeedbackLength,
    mediaNotePrefix,
    nextZoomLevel,
    runeLength,
  } from "./media";
  import { haptic } from "./telegram";

  let {
    item,
    asset,
    index,
    count,
    tr,
    addNote,
    writing = false,
    noteOpen = $bindable(false),
    onClose,
    onStep,
  }: {
    item: MediaItem;
    asset: MediaEntry;
    index: number;
    count: number;
    tr: Translate;
    addNote?: (text: string) => Promise<boolean>;
    writing?: boolean;
    noteOpen?: boolean;
    onClose: () => void;
    onStep: (step: number) => void;
  } = $props();

  let dialog: HTMLDialogElement;
  let stage: HTMLDivElement;
  let textarea = $state<HTMLTextAreaElement>();
  let closeBtn = $state<HTMLButtonElement>();
  let resetBtn = $state<HTMLButtonElement>();

  let scale = $state(1);
  let panX = $state(0);
  let panY = $state(0);
  let imgSize = $state<ImageSize>();
  let interacting = $state(false);
  let keyboardOffset = $state(0);
  let noteText = $state("");
  let noteError = $state(false);
  let viewerToast = $state("");
  let toastTimer: ReturnType<typeof setTimeout> | undefined;
  let lastItemKey = "";

  let swipeStart: Touch | undefined;
  let panTouch:
    | { id: number; x: number; y: number; panX: number; panY: number; moved: boolean }
    | undefined;
  let pinch: { dist: number; scale: number } | undefined;
  let mousePan: { id: number; x: number; y: number; panX: number; panY: number } | undefined;
  let lastTap: { time: number; x: number; y: number } | undefined;
  let lastTouchZoomAt = 0;

  const isImage = $derived(typeof asset === "object" && !asset.video);
  const position = $derived(tr("mini.media_position", { current: index + 1, count }));
  const date = $derived(new Date(item.at));
  const contextTag = $derived(mediaNotePrefix(item));
  const maxFeedbackLen = $derived(maxMediaFeedbackLength(item));
  const chips = $derived([
    { label: tr("mini.media_chip_spacing"), starter: `${tr("mini.media_chip_spacing")}: ` },
    { label: tr("mini.media_chip_contrast"), starter: `${tr("mini.media_chip_contrast")}: ` },
    { label: tr("mini.media_chip_copy"), starter: `${tr("mini.media_chip_copy")}: ` },
    { label: tr("mini.media_chip_looks_good"), starter: tr("mini.media_chip_looks_good") },
  ]);
  const starters = $derived(chips.map((chip) => chip.starter));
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
    window.addEventListener("resize", reclampPan);
    window.addEventListener("orientationchange", reclampPan);
    const ro =
      typeof ResizeObserver !== "undefined"
        ? new ResizeObserver(reclampPan)
        : undefined;
    ro?.observe(stage);
    return () => {
      ro?.disconnect();
      window.removeEventListener("resize", reclampPan);
      window.removeEventListener("orientationchange", reclampPan);
      clearTimeout(toastTimer);
      noteOpen = false;
      dialog.close();
    };
  });

  $effect(() => {
    if (!noteOpen) {
      keyboardOffset = 0;
      noteError = false;
      return;
    }
    const vv = window.visualViewport;
    const update = () => {
      keyboardOffset = keyboardInset(window.innerHeight, vv);
    };
    update();
    if (!vv) return;
    vv.addEventListener("resize", update);
    vv.addEventListener("scroll", update);
    return () => {
      vv.removeEventListener("resize", update);
      vv.removeEventListener("scroll", update);
    };
  });

  $effect(() => {
    const key = `${index}:${item.hash}`;
    if (key === lastItemKey) return;
    lastItemKey = key;
    resetZoom();
    imgSize = undefined;
    noteOpen = false;
    noteText = "";
    noteError = false;
  });

  // Feedback sheet unmounting with focus inside drops it to body; hand it back to the opener.
  let noteWasOpen = false;
  let noteBtn = $state<HTMLButtonElement>();
  $effect(() => {
    const open = noteOpen;
    if (noteWasOpen && !open) {
      queueMicrotask(() => {
        if (!dialog?.contains(document.activeElement) || document.activeElement === dialog) {
          noteBtn?.focus();
        }
      });
    }
    noteWasOpen = open;
  });

  function showViewerToast(message: string) {
    viewerToast = message;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => {
      viewerToast = "";
    }, 2_600);
  }

  function openNoteSheet() {
    if (!addNote) return;
    haptic?.selectionChanged();
    swipeStart = undefined;
    noteError = false;
    noteOpen = true;
    queueMicrotask(() => textarea?.focus());
  }

  function closeNoteSheet() {
    noteOpen = false;
    noteError = false;
  }

  function pickChip(starter: string) {
    haptic?.selectionChanged();
    noteText = clampRunes(
      applyFeedbackChip(noteText, starter, starters),
      maxFeedbackLen,
    );
    noteError = false;
    textarea?.focus();
  }

  async function submitFeedback(event: SubmitEvent) {
    event.preventDefault();
    if (!addNote || writing) return;
    const formatted = formatMediaNote(item, noteText);
    if (!formatted) return;
    noteError = false;
    const ok = await addNote(formatted);
    if (ok) {
      noteText = "";
      noteOpen = false;
      showViewerToast(tr("mini.media_feedback_sent"));
    } else {
      noteError = true;
    }
  }

  function reclampPan() {
    if (scale <= 1 || !stage) return;
    const rect = stage.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) return;
    const clamped = clampPan(panX, panY, scale, rect.width, rect.height, imgSize);
    panX = clamped.x;
    panY = clamped.y;
  }

  function resetZoom() {
    // The reset button unmounts at scale 1; move its focus first so keyboard
    // stepping keeps working after Enter, "0" or an arrow-key item change.
    if (resetBtn && document.activeElement === resetBtn) closeBtn?.focus();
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
      const anchored = anchorZoomPan(
        panX,
        panY,
        scale,
        next,
        clientX,
        clientY,
        rect.left + rect.width / 2,
        rect.top + rect.height / 2,
      );
      const nextPan = clampPan(anchored.x, anchored.y, next, rect.width, rect.height, imgSize);
      scale = next;
      panX = nextPan.x;
      panY = nextPan.y;
      return;
    }
    scale = next;
    if (rect) {
      const clamped = clampPan(panX, panY, next, rect.width, rect.height, imgSize);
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
    } else if (!noteOpen) {
      swipeStart = touch;
      panTouch = undefined;
    } else {
      swipeStart = undefined;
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
      const anchored = anchorZoomPan(
        panX,
        panY,
        scale,
        nextScale,
        midX,
        midY,
        rect.left + rect.width / 2,
        rect.top + rect.height / 2,
      );
      const clamped = clampPan(anchored.x, anchored.y, nextScale, rect.width, rect.height, imgSize);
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
        imgSize,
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
      if (!noteOpen && Math.abs(x) >= 45 && Math.abs(x) > Math.abs(y)) {
        lastTap = undefined;
        onStep(x > 0 ? -1 : 1);
      } else if (!noteOpen && isImage && Math.hypot(x, y) < 12) {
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
      imgSize,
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
    if (
      noteOpen ||
      event.target instanceof HTMLVideoElement ||
      event.target instanceof HTMLTextAreaElement ||
      event.target instanceof HTMLInputElement
    ) {
      return;
    }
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
    if (noteOpen) {
      closeNoteSheet();
    } else {
      onClose();
    }
  }}
  onclose={() => onClose()}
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
        <button type="button" class="reset-btn" bind:this={resetBtn} onclick={resetZoom}>
          {tr("mini.media_zoom_reset")} ({scale.toFixed(1).replace(/\.0$/, "")}×)
        </button>
      {/if}
      <button type="button" bind:this={closeBtn} aria-label={tr("mini.media_close")} onclick={onClose}>×</button>
    </div>
  </header>

  <!-- svelte-ignore a11y_no_static_element_interactions (zoom/pan gesture surface; keyboard reset and arrows live on dialog) -->
  <!-- biome-ignore lint/a11y/noStaticElementInteractions: zoom/pan gesture surface; keyboard reset and arrows live on dialog -->
  <div
    class="stage"
    class:image={isImage}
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
            onload={(event) => {
              const el = event.currentTarget as HTMLImageElement;
              if (el.naturalWidth > 0 && el.naturalHeight > 0) {
                imgSize = { width: el.naturalWidth, height: el.naturalHeight };
                reclampPan();
              }
            }}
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
    {#if addNote}
      <button
        type="button"
        class="note-btn"
        bind:this={noteBtn}
        aria-expanded={noteOpen}
        aria-controls="media-feedback-sheet"
        onclick={openNoteSheet}
      >
        {tr("mini.media_feedback")}
      </button>
    {/if}
    <button
      type="button"
      disabled={index === count - 1}
      aria-label={tr("mini.media_next")}
      onclick={() => onStep(1)}
    >
      ›
    </button>
  </footer>

  {#if viewerToast}
    <div class="viewer-toast" role="status">{viewerToast}</div>
  {/if}

  {#if noteOpen && addNote}
    <form
      id="media-feedback-sheet"
      class="feedback-sheet"
      style:bottom={keyboardOffset > 0 ? `${keyboardOffset}px` : undefined}
      onsubmit={submitFeedback}
    >
      <div class="sheet-context" title={contextTag}>{contextTag}</div>
      <div class="chip-row">
        {#each chips as chip (chip.label)}
          <button
            type="button"
            class="chip-btn"
            disabled={writing || chipExceedsLimit(noteText, chip.starter, starters, maxFeedbackLen)}
            onclick={() => pickChip(chip.starter)}
          >
            {chip.label}
          </button>
        {/each}
      </div>
      <textarea
        bind:this={textarea}
        rows="2"
        maxlength={maxFeedbackLen}
        required
        disabled={writing}
        placeholder={tr("mini.media_feedback_placeholder")}
        bind:value={noteText}
      ></textarea>
      {#if noteError}
        <p class="sheet-error" role="alert">{tr("mini.action_failed")}</p>
      {/if}
      <div class="sheet-actions">
        <button type="button" class="sheet-btn" disabled={writing} onclick={closeNoteSheet}>
          {tr("mini.cancel_action")}
        </button>
        <button
          type="submit"
          class="sheet-btn sheet-send"
          disabled={writing || !noteText.trim() || runeLength(noteText) > maxFeedbackLen}
        >
          {tr("mini.send_note")}
        </button>
      </div>
    </form>
  {/if}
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
    padding: var(--sa-t) var(--sa-r) var(--sa-b) var(--sa-l);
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
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    padding: 10px 12px;
    background: #16181d;
  }

  @media (max-width: 400px) {
    .caption {
      flex-basis: 100%;
      order: -1;
    }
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

  .stage.image {
    touch-action: none;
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
    flex: 1;
    min-width: 0;
    display: grid;
    gap: 4px;
    text-align: center;
    overflow-wrap: anywhere;
  }

  small {
    color: #b9bdc8;
  }

  .note-btn {
    padding: 0 11px;
    font: 600 12.5px var(--sans);
  }

  .viewer-toast {
    position: absolute;
    left: 12px;
    right: 12px;
    bottom: calc(70px + var(--sa-b));
    z-index: 3;
    pointer-events: none;
    padding: 8px 12px;
    border-radius: 8px;
    border: 1px solid #3b3f49;
    background: #23262ef0;
    color: #f0f1f4;
    font: 500 12.5px var(--sans);
    text-align: center;
  }

  .feedback-sheet {
    max-height: calc(100% - 60px);
    overflow-y: auto;
    position: absolute;
    inset-inline: 0;
    bottom: 0;
    z-index: 2;
    display: grid;
    gap: 8px;
    padding: 12px 12px calc(12px + var(--sa-b));
    border-top: 1px solid #3b3f49;
    border-radius: 14px 14px 0 0;
    background: #16181d;
    box-shadow: 0 -10px 28px rgba(0, 0, 0, 0.55);
  }

  .sheet-context {
    font: 500 11px var(--mono);
    color: #b9bdc8;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .chip-row {
    display: flex;
    flex-wrap: wrap;
    gap: 6px;
  }

  .chip-btn {
    min-width: 0;
    min-height: 44px;
    padding: 6px 12px;
    border-radius: 999px;
    font: 500 12px var(--sans);
  }

  .feedback-sheet textarea {
    width: 100%;
    box-sizing: border-box;
    min-height: 58px;
    padding: 8px 10px;
    border: 1px solid #3b3f49;
    border-radius: 8px;
    background: #0c0d10;
    color: #f0f1f4;
    font: 500 16px var(--sans);
    resize: vertical;
  }

  .sheet-error {
    margin: 0;
    color: #ff9c92;
    font: 500 12px var(--sans);
  }

  .sheet-actions {
    display: flex;
    justify-content: flex-end;
    gap: 8px;
  }

  .sheet-btn {
    min-width: 0;
    min-height: 44px;
    padding: 0 13px;
    font: 550 12.5px var(--sans);
  }

  .sheet-send {
    border-color: rgba(211, 96, 47, 0.65);
    background: rgba(211, 96, 47, 0.24);
    color: #ffd7c6;
  }
</style>
