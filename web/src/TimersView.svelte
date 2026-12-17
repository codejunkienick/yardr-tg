<script lang="ts">
  import { tick } from "svelte";
  import type { TimerRow, Translate } from "./api";
  import type { TimersActivity } from "./linesActivity.svelte";
  import { remainingText, scheduleText, secondsLeft, timerSummary, timerTarget, unlessText, whenLocal } from "./timerFormat";

  interface Props {
    timers: TimersActivity;
    now: number;
    lang: string;
    tr: Translate;
    /** Set only for tests: render in a fixed zone. */
    timeZone?: string;
  }

  let { timers, now, lang, tr, timeZone }: Props = $props();
  const list = $derived(timers.list);
  const stale = $derived(timers.issue === "offline");
  const incomplete = $derived(list?.partial || list?.limited);
  const rows = $derived((list?.items ?? []).filter((t) => !timers.by || t.by === timers.by));
  let listEl = $state<HTMLElement>();
  let titleEl = $state<HTMLElement>();
  let focusedID = "";

  const head = $derived(whenLocal(now, now, lang, false, timeZone));

  function toggle(id: string) {
    timers.open = timers.open === id ? "" : id;
  }

  function clearFilter() {
    timers.by = "";
    titleEl?.focus();
  }

  function trackFocus() {
    const a = document.activeElement as HTMLElement | null;
    focusedID = a && listEl?.contains(a) ? (a.closest<HTMLElement>("[data-timer]")?.dataset.timer ?? "") : "";
  }

  // A row can vanish between reads (fired, removed, dropped); keep focus in the
  // list, or on the persistent title once the list itself unmounts.
  $effect(() => {
    void rows;
    const id = focusedID;
    if (!id) return;
    void tick().then(() => {
      const a = document.activeElement;
      if (a && a !== document.body) return;
      (listEl ?? titleEl)?.focus({ preventScroll: true });
    });
  });

  const due = (t: TimerRow) => secondsLeft(t.due, now) <= 0;
</script>

<div class="timers-layout">
  <section class="timers-card" aria-labelledby="timers-title">
    <header class="timers-head">
      <h2 id="timers-title" tabindex="-1" bind:this={titleEl}>{tr("mini.timers_active")}</h2>
      {#if list}<span class="timers-count">{rows.length}{incomplete ? "+" : ""}</span>{/if}
      {#if stale}<span class="timers-stale">{tr("mini.timers_stale")}</span>{/if}
      <span class="timers-date">{head.day} · {head.zone}</span>
    </header>
    {#if timers.by}
      <div class="timers-filter">
        <span class="chip">
          <span>{tr("mini.timers_filter", { name: timers.by })}</span>
          <button type="button" class="chip-x" aria-label={tr("mini.timers_filter_remove", { name: timers.by })} onclick={clearFilter}>
            <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M6 6l12 12M18 6 6 18" /></svg>
          </button>
        </span>
      </div>
    {/if}
    {#if list && (list.partial || list.limited)}
      <div class="timers-note" role="note">
        {#if list.partial}<p>{tr("mini.timers_partial")}</p>{/if}
        {#if list.limited}<p>{tr("mini.timers_limited", { count: list.items.length })}</p>{/if}
      </div>
    {/if}
    {#if !list}
      {#if timers.issue === "offline"}
        <p class="timers-empty" role="status">{tr("mini.timers_unavailable")}</p>
      {:else if timers.issue !== "expired"}
        <p class="timers-empty" role="status">{tr("mini.loading")}</p>
      {/if}
    {:else if !rows.length}
      <p class="timers-empty" role="status">
        {#if incomplete}
          {tr(list.partial ? "mini.timers_partial" : "mini.timers_limited", { count: list.items.length })}
          {#if timers.by}
            <button type="button" class="link-btn" onclick={clearFilter}>{tr("mini.timers_show_all")}</button>
          {/if}
        {:else if timers.by}
          {tr("mini.timers_filtered_empty", { name: timers.by })}
          <button type="button" class="link-btn" onclick={clearFilter}>{tr("mini.timers_show_all")}</button>
        {:else}
          {tr("mini.timers_empty")}
        {/if}
      </p>
    {:else}
      <!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
      <ul class="timers-rows" bind:this={listEl} tabindex="-1" onfocusin={trackFocus}>
        {#each rows as t (t.id)}
          {@const open = timers.open === t.id}
          {@const at = whenLocal(Date.parse(t.due), now, lang, false, timeZone)}
          {@const exact = whenLocal(Date.parse(t.due), now, lang, true, timeZone)}
          {@const zone = at.zone !== head.zone ? ` ${at.zone}` : ""}
          <li class="timer" class:open data-timer={t.id}>
            <button type="button" class="timer-row" aria-expanded={open} aria-controls={`timer-${t.id}`} onclick={() => toggle(t.id)}>
              <span class="t-time">{at.today ? at.time : `${at.day} · ${at.time}`}{zone}</span>
              <span class="t-left" class:due={due(t)} aria-hidden="true">{remainingText(t.due, now, tr)}<svg class="chev" viewBox="0 0 24 24" aria-hidden="true"><path d="m6 9 6 6 6-6" /></svg></span>
              <span class="t-summary">{timerSummary(t, tr)}</span>
              <span class="t-addr">{t.by} → {timerTarget(t, tr)}</span>
              <span class="t-sched">{scheduleText(t, tr)}</span>
            </button>
            <span class="sr" role="status">{due(t) ? tr("mini.timers_due_now") : ""}</span>
            {#if open}
              <div class="timer-detail" id={`timer-${t.id}`}>
                <div class="detail-label">{tr("mini.timers_reason")}</div>
                <p class="detail-reason">{t.reason_hidden ? tr("mini.timers_reason_hidden") : t.reason || tr("mini.timers_no_reason")}</p>
                <dl>
                  <dt>{tr("mini.timers_next_due")}</dt>
                  <dd>{exact.day} · {exact.time} {exact.zone}</dd>
                  <dt>{tr("mini.timers_schedule")}</dt>
                  <dd>{scheduleText(t, tr)}</dd>
                  <dt>{tr("mini.timers_set_by")}</dt>
                  <dd>{t.by}</dd>
                  <dt>{tr("mini.timers_target")}</dt>
                  <dd>{tr(t.to_user ? "mini.timers_target_user" : "mini.timers_target_crew", { name: t.to })}</dd>
                  {#if t.every}
                    {@const end = t.ends ? whenLocal(Date.parse(t.ends), now, lang, false, timeZone) : undefined}
                    <dt>{tr("mini.timers_ends")}</dt>
                    <dd>{end ? `${end.day} · ${end.time} ${end.zone}` : tr("mini.timers_no_end")}</dd>
                  {/if}
                  {#if t.unless}
                    <dt>{tr("mini.timers_unless")}</dt>
                    <dd>{unlessText(t, tr)}</dd>
                  {/if}
                </dl>
              </div>
            {/if}
          </li>
        {/each}
      </ul>
    {/if}
  </section>
</div>

<style>
  .timers-layout { display: flex; flex-direction: column; gap: 7px; min-width: 0; width: 100%; max-width: 900px; }
  .timers-card { background: var(--surface); border: 1px solid var(--border-dim); border-radius: 16px; min-width: 0; overflow-wrap: anywhere; }
  .timers-head { display: flex; flex-wrap: wrap; align-items: center; gap: 4px 8px; padding: 12px 16px; border-bottom: 1px solid var(--border-dim); }
  .timers-head h2 { margin: 0; font-size: 1.25rem; font-weight: 650; }
  .timers-count { font-family: var(--mono); font-size: .875rem; color: var(--text-2); background: var(--surface-2); border: 1px solid var(--border); border-radius: 5px; padding: 1px 6px; }
  .timers-stale { font-size: .875rem; color: var(--wait-text); border: 1px solid var(--wait-border); border-radius: 5px; padding: 1px 6px; }
  .timers-date { margin-left: auto; font-size: .875rem; color: var(--muted); }
  .timers-filter { padding: 10px 14px; border-bottom: 1px solid var(--border-dim); }
  .chip { display: inline-flex; align-items: center; gap: 2px; min-height: 44px; padding: 0 4px 0 12px; border-radius: 9px; background: var(--selected); color: var(--accent); font-size: .9375rem; font-weight: 600; max-width: 100%; }
  .chip-x { display: grid; place-items: center; width: 44px; height: 44px; background: transparent; border: 0; color: inherit; cursor: pointer; }
  .chip-x svg { width: 16px; height: 16px; fill: none; stroke: currentColor; stroke-width: 2; stroke-linecap: round; }
  .timers-note { padding: 8px 14px; border-bottom: 1px solid var(--border-dim); font-size: .875rem; color: var(--wait-text); }
  .timers-note p, .timers-empty { margin: 0; }
  .timers-empty { padding: 14px; color: var(--muted); font-size: .9375rem; }
  .link-btn { min-height: 44px; padding: 0 4px; background: transparent; border: 0; color: var(--accent); font: inherit; font-weight: 600; cursor: pointer; }
  .timers-rows { list-style: none; margin: 0; padding: 0; }
  .timer { position: relative; }
  .timer + .timer { border-top: 1px solid var(--border-dim); }
  .timer.open { box-shadow: inset 3px 0 0 var(--accent); background: var(--surface-2); }
  .timer-row {
    display: grid; width: 100%; min-height: 44px; padding: 12px 16px; gap: 4px 12px; text-align: left;
    grid-template-columns: minmax(0, 1fr) auto; grid-template-areas: "time left" "summary summary" "addr addr" "sched sched";
    background: transparent; border: 0; color: inherit; font: inherit; cursor: pointer;
  }
  .t-time { grid-area: time; font-size: 1.0625rem; font-weight: 700; font-variant-numeric: tabular-nums; }
  .t-left { grid-area: left; display: inline-flex; align-items: center; gap: 6px; justify-self: end; font-size: .9375rem; font-weight: 650; color: var(--text-2); font-variant-numeric: tabular-nums; }
  .t-left.due { color: var(--wait-text); }
  .chev { width: 14px; height: 14px; fill: none; stroke: currentColor; stroke-width: 2; stroke-linecap: round; stroke-linejoin: round; transition: transform 0.15s; }
  .open .chev { transform: rotate(180deg); }
  .t-summary { grid-area: summary; font-size: 1.0625rem; font-weight: 650; min-width: 0; }
  .t-addr { grid-area: addr; font-size: .875rem; color: var(--text-2); font-weight: 600; min-width: 0; }
  .t-sched { grid-area: sched; font-size: .875rem; color: var(--text-2); font-weight: 600; }
  .timer-detail { padding: 0 14px 14px; border-top: 1px solid var(--border-dim); }
  .detail-label { margin-top: 10px; font-size: .875rem; font-weight: 700; color: var(--muted); }
  .detail-reason { margin: 6px 0 10px; font-size: 1rem; color: var(--text); white-space: pre-wrap; }
  dl { max-width: 560px; display: grid; grid-template-columns: fit-content(40%) minmax(0, 1fr); gap: 6px 16px; margin: 0; font-size: .9375rem; }
  dt { color: var(--muted); }
  dd { margin: 0; text-align: right; font-variant-numeric: tabular-nums; }
  .sr { position: absolute; width: 1px; height: 1px; overflow: hidden; clip-path: inset(50%); white-space: nowrap; }
  @media (min-width: 42rem) {
    .timer-row {
      grid-template-columns: 8rem minmax(0, 1fr) auto; grid-template-areas: "time summary left" "time addr sched"; align-items: baseline; gap: 4px 16px;
    }
    .t-sched { justify-self: end; }
  }
  @media (prefers-reduced-motion: reduce) { .chev { transition: none; } }
  .timer-row:focus-visible, .timers-rows:focus-visible { outline-offset: -3px; }
</style>
