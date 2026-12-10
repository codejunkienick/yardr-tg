<script lang="ts">
  import type { Detail, Translate } from "./api";
  import MediaGallery from "./MediaGallery.svelte";
  import StatusDot from "./StatusDot.svelte";
  import TimelineStop from "./TimelineStop.svelte";

  let { detail, tr, reduceMotion, onToggle, loadMedia, mediaIndex = $bindable() }: {
    detail: Detail; tr: Translate; reduceMotion: boolean; onToggle: () => void;
    loadMedia: (bead: string, hash: string, signal: AbortSignal) => Promise<Blob>;
    mediaIndex: number | undefined;
  } = $props();
  const ask = $derived(detail.asks?.[0]);
  const stops = $derived(detail.stops ?? []);
  const meta = $derived([detail.id, detail.depot,
    detail.revision && tr("mini.revision", { value: detail.revision.slice(0, 6) }),
  ].filter(Boolean).join(" · "));
</script>

<div class="detail-head" class:attention-wait={detail.state === "wait"} class:attention-fault={detail.state === "fault"}>
  <div class="detail-meta"><StatusDot tone={detail.state} />{meta}</div>
  <h2>{detail.title || detail.id}</h2>

  {#if ask}
    <div class="ask-banner">
      <div class="ask-banner-meta">{[tr("mini.ask_label", { n: ask.ask }), ask.asker].filter(Boolean).join(" · ")}</div>
      {#if ask.question}<div>{ask.question}</div>{/if}
    </div>
  {/if}
</div>

{#if detail.media?.length}
  <MediaGallery bead={detail.id} items={detail.media} {tr} {loadMedia} bind:index={mediaIndex} />
{/if}

<ol class="timeline">
  {#each stops as stop, index (index)}
    <TimelineStop {stop} {tr} {reduceMotion} {onToggle} last={index === stops.length - 1} />
  {/each}
</ol>

<style>
  .detail-head {
    background: var(--surface);
    border: 1px solid var(--border-dim);
    border-radius: 11px;
    padding: 10px 12px;
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .detail-head.attention-wait { border-left: 2px solid var(--wait); }
  .detail-head.attention-fault { border-left: 2px solid var(--fault); }

  .detail-head h2 {
    margin: 0;
    font-size: 14.5px;
    font-weight: 620;
    line-height: 1.32;
    color: var(--text);
  }

  .detail-meta {
    display: flex;
    flex-wrap: wrap;
    gap: 6px;
    align-items: center;
    font-family: var(--mono);
    font-size: 11px;
    color: var(--text-2);
  }

  .ask-banner {
    background: rgba(211, 96, 47, 0.1);
    border: 1px solid rgba(211, 96, 47, 0.35);
    border-radius: 8px;
    padding: 7px 9px;
    font-size: 12px;
    color: var(--text);
    line-height: 1.35;
  }

  .ask-banner-meta {
    font-family: var(--mono);
    font-size: 10.5px;
    color: var(--wait);
    margin-bottom: 3px;
  }

  .timeline {
    list-style: none;
    margin: 0;
    background: var(--surface);
    border: 1px solid var(--border-dim);
    border-radius: 11px;
    padding: 11px 12px;
    display: flex;
    flex-direction: column;
  }
</style>
