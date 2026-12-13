<script lang="ts">
  import { onMount } from "svelte";
  import type { MediaItem, Translate } from "./api";
  import { clampSlider, compareClipPaths, type MediaEntry, mediaTag, stepSlider } from "./media";

  let {
    beforeItem,
    afterItem,
    beforeAsset,
    afterAsset,
    tr,
    onClose,
  }: {
    beforeItem: MediaItem;
    afterItem: MediaItem;
    beforeAsset: MediaEntry;
    afterAsset: MediaEntry;
    tr: Translate;
    onClose: () => void;
  } = $props();

  let dialog: HTMLDialogElement;
  let wipeStage = $state<HTMLDivElement>();
  let layout = $state<"slider" | "side_by_side">("slider");
  let split = $state(50);
  let dragging = $state(false);
  let activePointerId: number | undefined;

  const beforeLabel = $derived(
    beforeItem.name || tr("mini.media_note", { seq: beforeItem.note_seq }),
  );
  const afterLabel = $derived(
    afterItem.name || tr("mini.media_note", { seq: afterItem.note_seq }),
  );
  // Ordinal first so two same-named or same-tagged images stay distinguishable.
  const beforeBadge = $derived(["1", mediaTag(beforeItem.name)].filter(Boolean).join(" "));
  const afterBadge = $derived(["2", mediaTag(afterItem.name)].filter(Boolean).join(" "));
  const clips = $derived(compareClipPaths(split));

  onMount(() => {
    dialog.showModal();
    return () => dialog.close();
  });

  function updateSplitFromClientX(clientX: number) {
    if (!wipeStage) return;
    const rect = wipeStage.getBoundingClientRect();
    if (rect.width <= 0) return;
    split = clampSlider(((clientX - rect.left) / rect.width) * 100);
  }

  function startDrag(event: PointerEvent) {
    if (event.button !== 0 && event.pointerType === "mouse") return;
    if (activePointerId !== undefined) return;
    activePointerId = event.pointerId;
    dragging = true;
    (event.currentTarget as HTMLElement).setPointerCapture(event.pointerId);
    updateSplitFromClientX(event.clientX);
  }

  function moveDrag(event: PointerEvent) {
    if (!dragging || event.pointerId !== activePointerId) return;
    updateSplitFromClientX(event.clientX);
  }

  function endDrag(event: PointerEvent) {
    if (event.pointerId !== activePointerId) return;
    activePointerId = undefined;
    dragging = false;
    const target = event.currentTarget as HTMLElement;
    if (target.hasPointerCapture(event.pointerId)) {
      target.releasePointerCapture(event.pointerId);
    }
  }

  function onLostCapture(event: PointerEvent) {
    if (event.pointerId !== activePointerId) return;
    activePointerId = undefined;
    dragging = false;
  }

  function handleSliderKey(event: KeyboardEvent) {
    const next = stepSlider(split, event.key, event.shiftKey);
    if (next === undefined) return;
    event.preventDefault();
    split = next;
  }
</script>

<dialog
  bind:this={dialog}
  aria-label={tr("mini.media_compare")}
  oncancel={(event) => {
    event.preventDefault();
    onClose();
  }}
  onclose={() => onClose()}
>
  <header>
    <fieldset class="mode-switch" aria-label={tr("mini.media_compare")}>
      <button
        type="button"
        class="mode-btn"
        aria-pressed={layout === "slider"}
        onclick={() => {
          layout = "slider";
        }}
      >
        {tr("mini.media_slider")}
      </button>
      <button
        type="button"
        class="mode-btn"
        aria-pressed={layout === "side_by_side"}
        onclick={() => {
          layout = "side_by_side";
          activePointerId = undefined;
          dragging = false;
        }}
      >
        {tr("mini.media_side_by_side")}
      </button>
    </fieldset>
    <button
      type="button"
      class="close-btn"
      aria-label={tr("mini.media_close")}
      onclick={onClose}
    >
      ×
    </button>
  </header>

  <div class="stage">
    {#if typeof beforeAsset === "object" && typeof afterAsset === "object"}
      {#if layout === "slider"}
        <!-- svelte-ignore a11y_no_static_element_interactions (pointer drag surface for inner role="slider" handle) -->
        <div
          class="wipe-stage"
          class:dragging
          bind:this={wipeStage}
          onpointerdown={startDrag}
          onpointermove={moveDrag}
          onpointerup={endDrag}
          onpointercancel={endDrag}
          onlostpointercapture={onLostCapture}
        >
          <img
            class="layer layer-after"
            src={afterAsset.url}
            alt={afterLabel}
            draggable="false"
            style:clip-path={clips.after}
          />
          <img
            class="layer layer-before"
            src={beforeAsset.url}
            alt={beforeLabel}
            draggable="false"
            style:clip-path={clips.before}
          />
          <span class="corner-pill left" aria-hidden="true">{beforeBadge}</span>
          <span class="corner-pill right" aria-hidden="true">{afterBadge}</span>
          <div
            class="divider"
            role="slider"
            tabindex="0"
            aria-label={tr("mini.media_slider")}
            aria-valuemin={0}
            aria-valuemax={100}
            aria-valuenow={Math.round(split)}
            aria-valuetext={`${Math.round(split)}%`}
            style:left={`${split}%`}
            onkeydown={handleSliderKey}
          >
            <span class="handle" aria-hidden="true">‹›</span>
          </div>
        </div>
      {:else}
        <div class="two-up">
          <figure class="pane">
            <img src={beforeAsset.url} alt={beforeLabel} draggable="false" />
            <figcaption>
              <span class="pane-tag">{beforeBadge}</span>
              <span class="pane-name">{beforeLabel}</span>
            </figcaption>
          </figure>
          <figure class="pane">
            <img src={afterAsset.url} alt={afterLabel} draggable="false" />
            <figcaption>
              <span class="pane-tag">{afterBadge}</span>
              <span class="pane-name">{afterLabel}</span>
            </figcaption>
          </figure>
        </div>
      {/if}
    {:else if beforeAsset === "failed" || afterAsset === "failed"}
      <span role="status">{tr("mini.media_unavailable")}</span>
    {:else}
      <span role="status">{tr("mini.loading")}</span>
    {/if}
  </div>

  <footer>
    <div class="meta-pair">
      <div class="meta-col">
        <span class="pane-tag">{beforeBadge}</span>
        <strong>{beforeLabel}</strong>
      </div>
      <div class="meta-col right">
        <strong>{afterLabel}</strong>
        <span class="pane-tag">{afterBadge}</span>
      </div>
    </div>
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
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    padding: 10px 12px;
    background: #16181d;
  }

  .mode-switch {
    display: inline-flex;
    gap: 4px;
    margin: 0;
    padding: 3px;
    border: 1px solid #30343d;
    border-radius: 9px;
    background: #101216;
  }

  .mode-btn {
    min-height: 44px;
    padding: 0 11px;
    border: 1px solid transparent;
    border-radius: 6px;
    background: transparent;
    color: #b9bdc8;
    font: 600 12px var(--sans);
  }

  .mode-btn[aria-pressed="true"] {
    border-color: #4b505d;
    background: #272b34;
    color: #f0f1f4;
  }

  .close-btn {
    flex: none;
    min-width: 44px;
    min-height: 44px;
    border: 1px solid #3b3f49;
    border-radius: 8px;
    background: #23262e;
    color: #f0f1f4;
    font: 24px/1 var(--sans);
  }

  .stage {
    display: grid;
    place-items: center;
    overflow: hidden;
    min-height: 0;
    padding: 6px;
  }

  .wipe-stage {
    position: relative;
    width: 100%;
    height: 100%;
    overflow: hidden;
    touch-action: none;
    user-select: none;
    cursor: ew-resize;
  }

  .layer {
    position: absolute;
    inset: 0;
    width: 100%;
    height: 100%;
    object-fit: contain;
    pointer-events: none;
  }

  .corner-pill {
    position: absolute;
    top: 8px;
    padding: 3px 7px;
    border-radius: 5px;
    background: #0c0d10cc;
    border: 1px solid #3b3f49;
    color: #f0f1f4;
    font: 600 11px var(--mono);
    pointer-events: none;
  }

  .corner-pill.left {
    left: 8px;
  }

  .corner-pill.right {
    right: 8px;
  }

  .divider {
    position: absolute;
    top: 0;
    bottom: 0;
    width: 44px;
    margin-left: -22px;
    cursor: ew-resize;
    outline: none;
  }

  .divider::before {
    content: "";
    position: absolute;
    top: 0;
    bottom: 0;
    left: 21px;
    width: 2px;
    background: #ffffffd8;
    box-shadow: 0 0 0 1px #0c0d10aa;
  }

  .handle {
    position: absolute;
    top: 50%;
    left: 50%;
    display: grid;
    place-items: center;
    width: 44px;
    height: 44px;
    transform: translate(-50%, -50%);
    border: 1.5px solid #ffffffdd;
    border-radius: 999px;
    background: #16181de6;
    color: #f0f1f4;
    font: 600 14px/1 var(--mono);
    box-shadow: 0 2px 8px #00000088;
  }

  .divider:focus-visible .handle {
    outline: 2px solid var(--focus-ring);
    outline-offset: 2px;
  }

  @media (prefers-reduced-motion: no-preference) {
    .wipe-stage:not(.dragging) .layer-before,
    .wipe-stage:not(.dragging) .layer-after {
      transition: clip-path 80ms linear;
    }

    .wipe-stage:not(.dragging) .divider {
      transition: left 80ms linear;
    }
  }

  .two-up {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 8px;
    width: 100%;
    height: 100%;
    min-height: 0;
  }

  .pane {
    display: grid;
    grid-template-rows: minmax(0, 1fr) auto;
    gap: 6px;
    margin: 0;
    min-height: 0;
    padding: 6px;
    border: 1px solid #262932;
    border-radius: 8px;
    background: #121419;
  }

  .pane img {
    width: 100%;
    height: 100%;
    object-fit: contain;
    min-height: 0;
  }

  .pane figcaption {
    display: flex;
    align-items: flex-start;
    gap: 6px;
    min-width: 0;
    font: 12px var(--mono);
    color: #b9bdc8;
  }

  .pane-name {
    overflow-wrap: anywhere;
  }

  .pane-tag {
    flex: none;
    padding: 2px 6px;
    border-radius: 4px;
    background: #23262e;
    border: 1px solid #3b3f49;
    color: #f0f1f4;
    font: 600 10px var(--mono);
  }

  .meta-pair {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    width: 100%;
    min-width: 0;
  }

  .meta-col {
    display: flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
    font-size: 12px;
  }

  .meta-col.right {
    justify-content: flex-end;
    text-align: right;
  }

  .meta-col strong {
    overflow-wrap: anywhere;
    font-weight: 500;
  }

  /* Narrow phones: stack the labeled panes (1 above, 2 below) so each keeps its size. */
  @media (max-width: 560px) {
    .two-up {
      grid-template-columns: minmax(0, 1fr);
      grid-template-rows: repeat(2, minmax(0, 1fr));
    }

    .meta-pair {
      flex-direction: column;
      align-items: stretch;
      gap: 4px;
    }

    .meta-col.right {
      flex-direction: row-reverse;
      justify-content: flex-end;
      text-align: left;
    }
  }
</style>
