<script lang="ts">
  // Read-only reader of one crew line's terminal. It reads through the
  // LineReader only: Refresh, Live/Pause and Retry. There is no input,
  // Interrupt, link or write of any kind here.
  import { type CrewMember, crewPhase, type Translate } from "./api";
  import type { LineReader } from "./linesActivity.svelte";
  import TerminalScreen from "./TerminalScreen.svelte";

  interface Props {
    reader: LineReader;
    /** The roster row of reader.name, if it is still listed. */
    member?: CrewMember;
    /** Model, context and age of that same row. */
    detail: string;
    lang: string;
    tr: Translate;
    onClose: () => void;
  }

  let { reader, member, detail, lang, tr, onClose }: Props = $props();
  let headingEl = $state<HTMLHeadingElement>();
  const phase = $derived(member ? crewPhase(member) : undefined);
  const clock = $derived(new Intl.DateTimeFormat(lang, { hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false }));
  const at = (t: number | undefined) => (t === undefined ? "" : clock.format(t));
  // A newer session of the same member, offered only on an explicit tap.
  const reopen = $derived(reader.issue === "ended" && member?.enabled && member.state === "running" && member.line_key && member.line_key !== reader.endedKey ? member.line_key : "");

  /** Moves focus into the reader when it opens. */
  export function focus() {
    headingEl?.focus({ preventScroll: true });
  }
</script>

<section class="reader-card" id="crew-reader" aria-labelledby="crew-reader-title">
  <button type="button" class="reader-back" onclick={onClose}>
    <span aria-hidden="true">‹</span>{tr("mini.crew_peek_back")}
  </button>
  <header class="reader-head">
    <h2 id="crew-reader-title" tabindex="-1" bind:this={headingEl}>
      <span class="reader-glyph" aria-hidden="true">&gt;_</span>{tr("mini.peek_terminal")}
    </h2>
    <button type="button" class="reader-close" aria-label={tr("mini.crew_peek_close")} onclick={onClose}>×</button>
  </header>

  <div class="reader-who">
    <div class="who-line">
      <strong class="who-name">{reader.name}</strong>
      {#if phase && reader.issue !== "ended"}
        <span class="who-phase {phase.tone}"><i aria-hidden="true">{phase.glyph}</i>{tr(phase.key)}</span>
      {:else if !member}
        <span class="who-phase off">{tr("mini.crew_no_session")}</span>
      {/if}
    </div>
    {#if member && detail && reader.issue !== "ended"}<div class="who-sub">{detail}</div>{/if}
  </div>

  <div class="screen-box">
    {#if reader.key}
      <div class="screen-bar">
        <span class="screen-mode" class:on={reader.live}>
          {#if reader.live}<i class="live-dot" aria-hidden="true"></i>{tr("mini.crew_peek_live_on")}{:else}{tr("mini.crew_peek_paused")}{/if}
        </span>
        {#if reader.capturedAt}<span class="screen-at">{tr("mini.crew_peek_captured", { time: at(reader.capturedAt) })}</span>{/if}
      </div>
    {/if}
    {#if reader.failedAt && reader.screen}
      <div class="screen-note warn" role="status">
        <span>{tr("mini.crew_peek_stale", { time: at(reader.failedAt), captured: at(reader.capturedAt) })}</span>
        <button type="button" class="reader-btn" disabled={reader.loading} onclick={reader.refresh}>{tr("mini.crew_peek_retry")}</button>
      </div>
    {/if}
    <div class="screen-body">
      {#if reader.issue === "ended"}
        <p class="screen-note" role="status">{tr("mini.crew_peek_ended")}</p>
        {#if reopen}
          <button type="button" class="reader-btn" onclick={() => reader.open(reader.name, reopen)}>{tr("mini.crew_peek_open_current")}</button>
        {/if}
      {:else if reader.issue === "unavailable"}
        <div class="screen-note warn" role="status">
          <span>{tr("mini.crew_peek_unavailable", { time: at(reader.failedAt) })}</span>
          <button type="button" class="reader-btn" disabled={reader.loading} onclick={reader.refresh}>{tr("mini.crew_peek_retry")}</button>
        </div>
      {:else if !reader.screen}
        <p class="screen-note" role="status">{tr("mini.loading")}</p>
      {:else if reader.screen.hidden}
        <p class="screen-note withheld" role="status">{tr("mini.crew_peek_withheld")}</p>
      {:else if !reader.screen.lines.trim()}
        <p class="screen-note" role="status">{tr("mini.crew_peek_blank")}</p>
      {:else}
        {#key reader.key}
          <TerminalScreen lines={reader.screen.lines} label={tr("mini.crew_peek_screen", { name: reader.name })} />
        {/key}
      {/if}
    </div>
  </div>

  <footer class="reader-foot">
    <span class="read-only">{tr("mini.crew_peek_read_only")}</span>
    {#if reader.key}
      <div class="reader-actions">
        <button type="button" class="reader-btn" disabled={reader.loading} onclick={reader.refresh}>{tr("mini.refresh")}</button>
        <button type="button" class="reader-btn live-btn" class:on={reader.live} onclick={() => reader.setLive(!reader.live)}>
          {tr(reader.live ? "mini.crew_peek_pause" : "mini.peek_live")}
        </button>
      </div>
    {/if}
  </footer>
</section>

<style>
  .reader-card {
    background: var(--surface);
    border: 1px solid var(--border-dim);
    border-radius: 16px;
    min-width: 0;
    display: flex;
    flex-direction: column;
    overflow-wrap: anywhere;
  }

  .reader-back {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    align-self: flex-start;
    min-height: 44px;
    margin: 4px 6px 0;
    padding: 0 8px;
    border: 0;
    border-radius: 8px;
    background: transparent;
    color: var(--accent);
    font: 600 .9375rem var(--sans);
    cursor: pointer;
  }

  .reader-back span { font-size: 18px; line-height: 1; }

  .reader-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 6px 14px 10px;
    border-bottom: 1px solid var(--border-dim);
  }

  .reader-head h2 {
    margin: 0;
    display: inline-flex;
    align-items: center;
    gap: 9px;
    font-size: 1.25rem;
    font-weight: 650;
  }

  .reader-head h2:focus { outline: none; }
  .reader-head h2:focus-visible { outline: 2px solid var(--focus-ring); outline-offset: 2px; }

  .reader-glyph {
    font-family: var(--mono);
    font-size: .875rem;
    color: var(--text-2);
  }

  .reader-close {
    display: none;
    width: 44px;
    height: 44px;
    border: 0;
    border-radius: 8px;
    background: transparent;
    color: var(--text-2);
    font-size: 20px;
    cursor: pointer;
  }

  @media (min-width: 821px) {
    .reader-card { position: sticky; top: 0; }
    .reader-back { display: none; }
    .reader-head { padding-top: 8px; padding-bottom: 8px; }
    .reader-close { display: inline-flex; align-items: center; justify-content: center; }
  }

  .reader-who {
    padding: 12px 16px 4px;
    display: flex;
    flex-direction: column;
    gap: 4px;
  }

  .who-line {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 4px 12px;
  }

  .who-name { font-size: 1.0625rem; font-weight: 650; min-width: 0; }

  .who-phase {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    margin-left: auto;
    font-size: .875rem;
    font-weight: 600;
    color: var(--idle-text);
  }

  .who-phase i { font-style: normal; font-size: .875rem; line-height: 1; }
  .who-phase.run { color: var(--run-text); }
  .who-phase.wait { color: var(--wait-text); }
  .who-phase.fault { color: var(--fault-text); }
  .who-phase.idle { color: var(--text-2); }

  .who-sub { font-size: .875rem; color: var(--text-2); font-variant-numeric: tabular-nums; }

  .screen-box {
    margin: 10px 14px 0;
    background: var(--surface-inset);
    border: 1px solid var(--border);
    border-radius: 8px;
    min-width: 0;
    --term-max-height: min(36vh, 360px);
  }

  .screen-bar {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 4px 10px;
    padding: 8px 10px;
    border-bottom: 1px solid var(--border-dim);
    font-size: .875rem;
    color: var(--muted);
  }

  .screen-mode { font-weight: 700; color: var(--main); display: inline-flex; align-items: center; gap: 6px; }
  .screen-mode.on { color: var(--run-text); }
  .screen-at { font-variant-numeric: tabular-nums; }

  .live-dot {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: var(--run);
    flex-shrink: 0;
  }

  .screen-body {
    padding: 10px;
    display: flex;
    flex-direction: column;
    gap: 8px;
    min-height: 88px;
  }

  .screen-note {
    margin: 0;
    font-size: .875rem;
    color: var(--text-2);
  }

  .screen-note.warn {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 6px 10px;
    color: var(--wait-text);
  }

  .screen-box > .screen-note.warn {
    padding: 6px 10px;
    border-bottom: 1px solid var(--border-dim);
  }

  .screen-note.withheld { color: var(--wait-text); }

  .reader-foot {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 10px 14px 14px;
  }

  .read-only { font-size: .875rem; color: var(--muted); }

  .reader-actions {
    display: flex;
    flex-wrap: wrap;
    gap: 8px;
    margin-left: auto;
  }

  .reader-btn {
    min-height: 44px;
    min-width: 44px;
    padding: 6px 14px;
    border: 1px solid var(--border);
    border-radius: 8px;
    background: var(--surface-2);
    color: var(--text);
    font: 600 .875rem var(--sans);
    cursor: pointer;
    align-self: flex-start;
  }

  .reader-btn:disabled { color: var(--secondary); cursor: default; }

  .reader-back:focus-visible, .reader-close:focus-visible, .reader-btn:focus-visible {
    outline: 2px solid var(--focus-ring);
    outline-offset: 1px;
  }

  .live-btn.on {
    background: var(--surface-active);
    border-color: var(--accent);
    color: var(--accent);
  }
</style>
