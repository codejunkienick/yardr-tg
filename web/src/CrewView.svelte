<script lang="ts">
  import { tick } from "svelte";
  import { type CrewMember, type CrewRoster, crewPhase, formatDuration, type Translate } from "./api";
  import CrewTerminal from "./CrewTerminal.svelte";
  import type { LineReader, TimersActivity } from "./linesActivity.svelte";
  import { countFor, countText, remainingText, timerSummary, timerTarget, whenLocal } from "./timerFormat";

  interface Props {
    roster?: CrewRoster;
    loading: boolean;
    /** The shown roster is the last good one and a refresh failed. */
    stale: boolean;
    /** No roster could be read; the status banner explains why. */
    error: boolean;
    now: number;
    lang?: string;
    tr: Translate;
    timers?: TimersActivity;
    /** Count taps filter Timers by member; a preview opens that timer. */
    showTimers?: (o: { by?: string; open?: string; member?: string }) => void;
    /** Member whose count regains focus after Back from Timers. */
    focusMember?: string;
    onFocusRestored?: () => void;
    /** Read-only line terminal; absent, rows offer no Terminal peek. */
    reader?: LineReader;
    onCloseReader?: () => void;
  }

  let { roster, loading, stale, error, now, lang = "en", tr, timers, showTimers, focusMember = "", onFocusRestored, reader, onCloseReader }: Props = $props();
  let layoutEl = $state<HTMLElement>();
  const timerList = $derived(timers?.list);
  const timersStale = $derived(timers?.issue === "offline");
  const next = $derived((timerList?.items ?? []).slice(0, 3));

  $effect(() => {
    const name = focusMember;
    if (!name) return;
    void tick().then(() => {
      const row = [...(layoutEl?.querySelectorAll<HTMLElement>("[data-crew]") ?? [])].find((el) => el.dataset.crew === name);
      const target = row?.querySelector<HTMLElement>("button.crew-timers") ?? row ?? layoutEl?.querySelector<HTMLElement>("#crew-title");
      target?.focus({ preventScroll: true });
      row?.scrollIntoView({ block: "nearest" });
      onFocusRestored?.();
    });
  });
  const members = $derived(roster?.members ?? []);
  const reading = $derived(reader?.name ?? "");
  // The reader shows the open member's own row, never a neighbour's.
  const readerMember = $derived(reading ? members.find((m) => m.name === reading) : undefined);
  const live = $derived(members.filter((m) => m.state === "running").length);

  function since(at: string | undefined): number | undefined {
    const t = at ? Date.parse(at) : Number.NaN;
    return Number.isNaN(t) ? undefined : Math.max(0, Math.floor((now - t) / 1000));
  }

  function modelText(m: CrewMember): string {
    if (!m.model) return tr("mini.crew_model_unknown");
    return tr(m.model_source === "live" ? "mini.crew_model_live" : "mini.crew_model_configured", { model: m.model });
  }

  function readerDetail(m: CrewMember | undefined): string {
    if (!m) return "";
    const parts = [modelText(m)];
    if (m.state === "running") {
      if (m.context_pct === undefined) parts.push(tr("mini.crew_context_unknown"));
      else {
        parts.push(tr("mini.crew_context", { pct: Math.round(m.context_pct) }));
        if (m.context_at) parts.push(sampled(m.context_at));
      }
      const up = formatDuration(since(m.started_at), tr);
      if (up) parts.push(tr("mini.crew_uptime", { age: up }));
    }
    return parts.join(" · ");
  }

  function sampled(at: string | undefined): string {
    const age = since(at);
    if (age === undefined) return "";
    return age < 5 ? tr("mini.crew_sampled_now") : tr("mini.crew_sampled_ago", { age: formatDuration(age, tr) });
  }
</script>

<div class="crew-layout" class:reading bind:this={layoutEl}>
  <div class="crew-main">
  {#if !roster}
    {#if loading || !error}
      <div class="empty-card" role="status">{tr("mini.loading")}</div>
    {/if}
  {:else}
    <section class="crew-card" aria-labelledby="crew-title">
      <header class="crew-head">
        <h2 id="crew-title" tabindex="-1">{tr("mini.crew")}</h2>
        <span class="crew-count">{members.length}</span>
        {#if stale}<span class="crew-stale">{tr("mini.crew_stale")}</span>{/if}
        <span class="crew-live">{tr("mini.crew_live", { count: live })}</span>
      </header>
      {#if timersStale && timerList}
        <div class="crew-note" role="status">{tr("mini.timers")} · {tr("mini.timers_stale")}</div>
      {/if}
      {#if roster.partial || roster.limited}
        <div class="crew-note" role="note">
          {#if roster.partial}<p>{tr("mini.crew_partial")}</p>{/if}
          {#if roster.limited}<p>{tr("mini.crew_limited", { count: members.length })}</p>{/if}
        </div>
      {/if}
      {#if !members.length}
        <p class="crew-empty" role="status">{tr("mini.crew_empty")}</p>
      {:else}
        <ul class="crew-rows">
          {#each members as m (m.name)}
            {@const phase = crewPhase(m)}
            {@const uptime = m.state === "running" ? formatDuration(since(m.started_at), tr) : ""}
            {@const count = countFor(timerList, timersStale, m.name)}
            <li class="crew-row" class:selected={reading === m.name} data-crew={m.name} tabindex="-1">
              <div class="crew-line">
                <span class="crew-name">{m.name}</span>
                <span class="crew-phase {phase.tone}"><i aria-hidden="true">{phase.glyph}</i>{tr(phase.key)}</span>
              </div>
              <div class="crew-line crew-sub">
                <span class="crew-model">{modelText(m)}{#if uptime}<span class="crew-uptime">{` · ${tr("mini.crew_uptime", { age: uptime })}`}</span>{/if}</span>
              </div>
              <div class="crew-line crew-sub">
                {#if m.state !== "running"}
                  <span class="crew-muted">{tr("mini.crew_no_session")}</span>
                {:else if m.context_pct !== undefined}
                  <span class="crew-context">
                    <span class="crew-track" aria-hidden="true"
                      ><span class="crew-fill" class:hot={m.context_pct >= 80} style={`width:${Math.min(100, Math.max(0, m.context_pct))}%`}></span></span
                    >{tr("mini.crew_context", { pct: Math.round(m.context_pct) })}
                  </span>
                  {#if m.context_at}<span class="crew-sample">{sampled(m.context_at)}</span>{/if}
                {:else}
                  <span class="crew-muted">{tr("mini.crew_context_unknown")}</span>
                {/if}
              </div>
              <div class="crew-line crew-sub">
                {#if timers}
                  {#if count.n > 0}
                    <button type="button" class="crew-timers" aria-label={tr("mini.timers_by_member_count", { name: m.name, count: countText(count, tr) })} onclick={() => showTimers?.({ by: m.name, member: m.name })}>
                      <svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="13" r="8" /><path d="M12 9v4l2 2M9 2h6" /></svg>{countText(count, tr)}<svg class="go" viewBox="0 0 24 24" aria-hidden="true"><path d="m9 6 6 6-6 6" /></svg>
                    </button>
                  {:else}
                    <span class="crew-muted crew-timers-none">{countText(count, tr)}</span>
                  {/if}
                {/if}
                {#if reader && m.enabled && m.state === "running" && m.line_key}
                  {@const key = m.line_key}
                  <button type="button" class="crew-peek" data-crew-peek={m.name} aria-controls={reading === m.name ? "crew-reader" : undefined}
                    aria-current={reading === m.name ? "true" : undefined} aria-label={tr("mini.crew_peek_open", { name: m.name })}
                    onclick={() => reader.open(m.name, key)}>
                    <span aria-hidden="true">&gt;_</span>{tr("mini.peek_terminal")}
                  </button>
                {/if}
              </div>
            </li>
          {/each}
        </ul>
      {/if}
    </section>
  {/if}
  </div>
  {#if reader && reading}
    <CrewTerminal {reader} member={readerMember} detail={readerDetail(readerMember)} {lang} {tr} onClose={() => onCloseReader?.()} />
  {:else if timers}
    <section class="crew-card next-timers" aria-labelledby="next-timers-title">
      <header class="crew-head">
        <h2 id="next-timers-title">{tr("mini.timers_next")}</h2>
        {#if timersStale && timerList}<span class="crew-stale">{tr("mini.timers_stale")}</span>{/if}
        <button type="button" class="view-all" onclick={() => showTimers?.({ member: "" })}>{tr("mini.timers_view_all")}<svg viewBox="0 0 24 24" aria-hidden="true"><path d="m9 6 6 6-6 6" /></svg></button>
      </header>
      {#if !timerList}
        <p class="crew-empty" role="status">{timers.issue ? tr("mini.timers_unavailable") : tr("mini.loading")}</p>
      {:else if !next.length}
        <p class="crew-empty" role="status">{timerList.partial || timerList.limited ? tr("mini.timers_partial") : tr("mini.timers_empty")}</p>
      {:else}
        <ul class="crew-rows">
          {#each next as t (t.id)}
            {@const at = whenLocal(Date.parse(t.due), now, lang)}
            <li>
              <button type="button" class="next-row" onclick={() => showTimers?.({ open: t.id, member: "" })}>
                <span class="n-time">{at.today ? at.time : `${at.day} · ${at.time}`} {at.zone}</span>
                <span class="n-left" class:due={Date.parse(t.due) <= now}>{remainingText(t.due, now, tr)}</span>
                <span class="n-summary">{timerSummary(t, tr)}</span>
                <span class="n-addr">{t.by} → {timerTarget(t, tr)}</span>
              </button>
            </li>
          {/each}
        </ul>
      {/if}
    </section>
  {/if}
</div>

<style>
  .crew-layout {
    display: flex;
    flex-direction: column;
    gap: 7px;
    min-width: 0;
    width: 100%;
    max-width: 720px;
  }

  .crew-main { min-width: 0; }

  .crew-timers {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    min-height: 44px;
    padding: 0;
    background: transparent;
    border: 0;
    color: var(--accent);
    font: inherit;
    font-weight: 600;
    cursor: pointer;
  }

  .crew-timers svg, .view-all svg { width: 14px; height: 14px; fill: none; stroke: currentColor; stroke-width: 2; stroke-linecap: round; stroke-linejoin: round; }


  .view-all {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    margin-left: auto;
    min-height: 44px;
    padding: 0 4px;
    background: transparent;
    border: 0;
    color: var(--accent);
    font: inherit;
    font-weight: 600;
    cursor: pointer;
  }

  .next-row {
    display: grid;
    grid-template-columns: minmax(0, 1fr) auto;
    gap: 4px 12px;
    width: 100%;
    min-height: 44px;
    padding: 12px 16px;
    text-align: left;
    background: transparent;
    border: 0;
    color: inherit;
    font: inherit;
    cursor: pointer;
  }

  .n-time { font-weight: 700; font-variant-numeric: tabular-nums; }
  .n-left.due { color: var(--wait-text); }
  .n-summary { grid-column: 1 / -1; font-size: 1.0625rem; font-weight: 650; min-width: 0; }
  .n-left { font-size: .9375rem; font-weight: 650; color: var(--text-2); font-variant-numeric: tabular-nums; }
  .n-addr { grid-column: 1 / -1; font-size: .875rem; color: var(--text-2); }
  .next-timers li + li { border-top: 1px solid var(--border-dim); }

  /* Narrow screens reach timers through the member counts and the Timers tab. */
  .next-timers { display: none; }

  @media (min-width: 821px) {
    .crew-layout {
      display: grid;
      grid-template-columns: minmax(0, 1.15fr) minmax(0, 1fr);
      align-items: start;
      gap: 16px;
      max-width: none;
    }
    .next-timers { display: block; }
  }

  .crew-card {
    background: var(--surface);
    border: 1px solid var(--border-dim);
    border-radius: 16px;
    min-width: 0;
    overflow-wrap: anywhere;
  }

  /* Phone: the reader replaces the list. From 821 px it takes the Next timers slot. */
  .crew-layout.reading > .crew-main { display: none; }

  @media (min-width: 821px) {
    .crew-layout.reading > .crew-main { display: block; }
  }

  .crew-head {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 4px 8px;
    padding: 12px 16px;
    border-bottom: 1px solid var(--border-dim);
  }

  .crew-head h2 {
    margin: 0;
    font-size: 1.25rem;
    font-weight: 650;
  }


  .crew-count {
    font-family: var(--mono);
    font-size: .875rem;
    color: var(--text-2);
    background: var(--surface-2);
    border: 1px solid var(--border);
    border-radius: 5px;
    padding: 1px 6px;
  }

  .crew-stale {
    font-size: .875rem;
    color: var(--wait-text);
    border: 1px solid var(--wait-border);
    border-radius: 5px;
    padding: 1px 6px;
  }

  .crew-live {
    margin-left: auto;
    font-size: .875rem;
    color: var(--muted);
  }

  .crew-note {
    padding: 8px 14px;
    border-bottom: 1px solid var(--border-dim);
    font-size: .875rem;
    color: var(--wait-text);
  }

  .crew-note p, .crew-empty { margin: 0; }
  .crew-empty { padding: 14px; color: var(--muted); font-size: .9375rem; }

  .crew-rows {
    list-style: none;
    margin: 0;
    padding: 0;
  }

  .crew-row {
    display: flex;
    flex-direction: column;
    gap: 8px;
    padding: 16px;
    min-height: 44px;
  }

  .crew-row + .crew-row { border-top: 1px solid var(--border-dim); }
  .crew-row.selected { background: var(--selected); box-shadow: inset 3px 0 0 var(--accent); }

  .crew-peek {
    background: var(--surface-2);
    display: inline-flex;
    align-items: center;
    gap: 7px;
    min-height: 44px;
    margin-left: auto;
    padding: 0 8px;
    border: 0;
    border-radius: 8px;
    color: var(--accent);
    font: 600 .875rem var(--sans);
    cursor: pointer;
  }

  .crew-peek span { font-family: var(--mono); font-size: .875rem; }
  .crew-peek[aria-current="true"] { background: var(--surface-active); }
  .crew-peek:focus-visible { outline: 2px solid var(--focus-ring); outline-offset: 1px; }

  .crew-line {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 4px 12px;
    min-width: 0;
  }

  .crew-name {
    font-size: 1.0625rem;
    font-weight: 650;
    min-width: 0;
  }

  .crew-phase {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    font-size: .875rem;
    font-weight: 600;
    color: var(--idle-text);
    margin-left: auto;
    text-align: right;
    overflow-wrap: anywhere;
  }

  .crew-phase i { font-style: normal; font-size: .875rem; line-height: 1; }
  .crew-phase.run { color: var(--run-text); }
  .crew-phase.wait { color: var(--wait-text); }
  .crew-phase.fault { color: var(--fault-text); }
  .crew-phase.idle { color: var(--text-2); }

  .crew-sub {
    font-size: .875rem;
    color: var(--text-2);
  }

  .crew-model { min-width: 0; }
  .crew-uptime { font-variant-numeric: tabular-nums; }

  .crew-context {
    display: inline-flex;
    align-items: center;
    gap: 8px;
    font-variant-numeric: tabular-nums;
  }

  .crew-track {
    position: relative;
    width: 72px;
    height: 5px;
    border-radius: 99px;
    background: var(--surface-2);
    overflow: hidden;
    flex-shrink: 0;
  }

  .crew-fill {
    position: absolute;
    inset: 0 auto 0 0;
    border-radius: 99px;
    background: var(--accent);
  }

  .crew-fill.hot { background: var(--wait); }

  .crew-muted {
    color: var(--muted);
  }

  .crew-sample {
    font-variant-numeric: tabular-nums;
    font-size: .875rem;
    color: var(--muted);
  }
  .crew-row:focus-visible, .next-row:focus-visible { outline-offset: -3px; }
</style>
