<script lang="ts">
  import { slide } from "svelte/transition";
  import { formatDuration, type Screen, type Stop, type Translate } from "./api";
  import TerminalPeek from "./TerminalPeek.svelte";

  let { stop, last, tr, reduceMotion, onToggle, bead, live, loadScreen, interruptSession }: {
    stop: Stop; last: boolean; tr: Translate; reduceMotion: boolean; onToggle: () => void;
    bead: string; live: boolean;
    loadScreen: (bead: string, signal: AbortSignal) => Promise<Screen>;
    interruptSession: (bead: string) => Promise<void>;
  } = $props();
  let expanded = $state(false);
  const slideOptions = $derived({ duration: reduceMotion ? 0 : 160 });
  const current = $derived(stop.status === "current");
  const upcoming = $derived(stop.status === "upcoming");
  const hasNotes = $derived(Boolean(stop.notes?.length));
  const hasDetails = $derived(current ? Boolean(stop.error || hasNotes) : hasNotes);
  const nodeTone = $derived(current ? `now-${stop.tone || "idle"}` : upcoming ? "upcoming" : stop.tone === "fault" ? "fault" : "done");
  const label = $derived(stop.attempt > 1 ? tr("mini.attempt", { stage: stop.stage, n: stop.attempt }) : stop.stage);
  const meta = $derived([stop.route_name, stop.route_name === stop.model ? "" : stop.model, formatDuration(stop.duration_sec, tr), current ? "" : stop.outcome].filter(Boolean).join(" · "));

  function toggle() {
    expanded = !expanded;
    if (hasDetails) onToggle();
  }
</script>

{#snippet details()}
  {#if current && stop.error}<div class="stop-err">{stop.error}</div>{/if}
  {#each stop.notes ?? [] as note}
    <div class="stop-note">{#if note.author}<span class="stop-note-author">{note.author}</span>{/if}{note.text}</div>
  {/each}
  {#if !hasDetails}{tr("mini.no_notes")}{/if}
{/snippet}

<li class="stop" class:last aria-current={current ? "step" : undefined}>
  <div class="rail-col" aria-hidden="true">
    <i class={["rail-node", nodeTone]}></i>
    {#if !last}<div class="rail-line" class:dotted={current || upcoming}></div>{/if}
  </div>

  <div class="stop-body">
    {#if upcoming}
      <div class="stop-line upcoming-txt">
        <strong>{stop.stage}</strong>
        <span class="stop-mono">{tr(stop.terminal ? "mini.final_stop" : "mini.upcoming")}</span>
      </div>
    {:else if current}
      <span class="current">{tr("mini.current_step")}</span>
      <div class="stop-line">
        <strong>{label}</strong><span class="stop-mono">{meta}</span>
      </div>
      {#if hasDetails}<div class="stop-card">{@render details()}</div>{/if}
      {#if live}<TerminalPeek {bead} {tr} {loadScreen} {interruptSession} {onToggle} />{/if}
    {:else}
      <button type="button" class="stop-toggle" aria-expanded={expanded} onclick={toggle}>
        <span class="stop-line">
          <strong>{label}</strong><span class="stop-mono">{meta}<span aria-hidden="true">{expanded ? " ▾" : " ▸"}</span></span>
        </span>
      </button>
      {#if stop.error}<div class="stop-err stop-err-rail">{stop.error}</div>{/if}
      {#if expanded}<div class="stop-card" transition:slide={slideOptions}>{@render details()}</div>{/if}
    {/if}
  </div>
</li>

<style>
  @keyframes pulse-run {
    0%, 100% { box-shadow: 0 0 0 3px rgba(76, 195, 138, 0.22); }
    50% { box-shadow: 0 0 0 6px rgba(76, 195, 138, 0.08); }
  }

  .stop {
    display: grid;
    grid-template-columns: 18px 1fr;
    gap: 9px;
  }

  .rail-col {
    display: flex;
    flex-direction: column;
    align-items: center;
  }

  .rail-node {
    width: 9px;
    height: 9px;
    border-radius: 50%;
    margin-top: 16px;
    background: var(--muted);
    flex-shrink: 0;
  }

  .rail-node.done { background: var(--dot-past); }
  .rail-node.now-run {
    background: var(--run);
    animation: pulse-run 2s ease-in-out infinite;
  }
  .rail-node.now-wait {
    background: var(--wait);
    box-shadow: 0 0 0 4px rgba(211, 96, 47, 0.22);
  }
  .rail-node.now-fault {
    background: var(--fault);
    box-shadow: 0 0 0 4px rgba(229, 103, 90, 0.22);
  }
  .rail-node.now-idle {
    background: var(--dot-now-idle);
    box-shadow: 0 0 0 3px rgba(174, 180, 188, 0.16);
  }
  .rail-node.fault { background: var(--fault); }
  .rail-node.upcoming {
    background: transparent;
    border: 1.5px solid var(--border-strong);
  }

  .rail-line {
    width: 1.5px;
    flex: 1;
    min-height: 12px;
    background: var(--rail);
    margin: 2px 0;
  }

  .rail-line.dotted {
    background: none;
    border-left: 1.5px dotted var(--border-strong);
    width: 0;
  }

  .stop-body {
    padding-bottom: 4px;
    min-width: 0;
  }

  .stop.last .stop-body { padding-bottom: 0; }

  .stop-toggle {
    width: 100%;
    min-height: 44px;
    padding: 0;
    border: 0;
    border-radius: 6px;
    background: transparent;
    color: inherit;
    font: inherit;
    text-align: left;
    cursor: pointer;
    display: flex;
    align-items: center;
  }

  .current { display: block; margin-top: 8px; font-weight: 650; color: var(--accent); }

  .stop-line {
    width: 100%;
    min-height: 40px;
    display: flex;
    justify-content: space-between;
    align-items: center;
    gap: 4px 8px;
    flex-wrap: wrap;
    font-size: 1rem;
    color: var(--text-2);
  }

  .stop-line strong {
    color: var(--text);
    font-weight: 560;
    font-size: 1rem;
    overflow-wrap: anywhere;
  }

  .stop-line.upcoming-txt strong,
  .stop-line.upcoming-txt {
    color: var(--muted);
    font-weight: 450;
  }

  .stop-mono {
    font-family: var(--mono);
    font-size: 0.875rem;
    color: var(--muted);
    overflow-wrap: anywhere;
  }

  .stop-card {
    margin-top: 4px;
    background: var(--inset);
    border: 1px solid var(--border);
    border-radius: 8px;
    padding: 12px;
    color: var(--main);
    font-size: 1rem;
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .stop-note {
    line-height: 1.5;
    white-space: pre-wrap;
    overflow-wrap: anywhere;
  }

  .stop-note-author {
    font-family: var(--mono);
    font-size: 0.875rem;
    color: var(--muted);
    display: block;
    margin-bottom: 4px;
  }

  .stop-err-rail { margin-bottom: 4px; }

  .stop-err {
    color: var(--fault-text);
    font-family: var(--mono);
    font-size: 0.875rem;
    line-height: 1.5;
    white-space: pre-wrap;
    overflow-wrap: anywhere;
  }

  @media (prefers-reduced-motion: reduce) {
    .rail-node.now-run { animation: none; }
  }
</style>
