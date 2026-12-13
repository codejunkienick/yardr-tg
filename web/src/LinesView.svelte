<script lang="ts">
  import { onMount, tick } from "svelte";
  import { fade } from "svelte/transition";
  import {
    type CrewRoster,
    defaultCountdown,
    formatDuration,
    type Home,
    type LineBadge,
    quotaShouldAutoExpand,
    quotaTone,
    type Translate,
  } from "./api";
  import CrewView from "./CrewView.svelte";
  import type { CrewIssue, LineReader, TimersActivity } from "./linesActivity.svelte";
  import { listKeys } from "./listKeys";
  import StatusDot from "./StatusDot.svelte";
  import type { LinesSection } from "./state.svelte";
  import TimersView from "./TimersView.svelte";

  interface Props {
    home?: Home;
    now: number;
    lang: string;
    error: boolean;
    fadeDuration: number;
    tr: Translate;
    openDetail: (id: string) => void;
    onHelp: () => void;
    expanded: Record<string, boolean>;
    landings?: Record<string, boolean>;
    quotaManual?: boolean | null;
    section?: LinesSection;
    selectSection?: (next: LinesSection) => void;
    crew?: { roster?: CrewRoster; loading: boolean; issue?: CrewIssue };
    timers?: TimersActivity;
    showTimers?: (o: { by?: string; open?: string; member?: string }) => void;
    crewFocus?: string;
    onCrewFocused?: () => void;
    /** Read-only crew line terminal opened from a Crew row. */
    lineReader?: LineReader;
    onCloseReader?: () => void;
    /** From 821 px the reader sits beside Crew instead of replacing it. */
    wide?: boolean;
    /** Depots scroll kept while another section is shown. */
    depotsScroll?: number;
    /** Row to refocus on return from a parcel opened here. */
    focusID?: string;
    onFocusRestored?: () => void;
  }

  let {
    home,
    now,
    lang,
    error,
    fadeDuration,
    tr,
    openDetail,
    onHelp,
    expanded = $bindable({}),
    landings = $bindable({}),
    quotaManual = $bindable(null),
    section = "depots",
    selectSection,
    crew,
    timers,
    showTimers,
    crewFocus = "",
    onCrewFocused,
    lineReader,
    onCloseReader,
    wide = false,
    depotsScroll = $bindable(0),
    focusID = "",
    onFocusRestored,
  }: Props = $props();
  let mainEl = $state<HTMLElement>();
  let depotsBtn = $state<HTMLButtonElement>();

  function pickSection(next: LinesSection) {
    if (next === section) return;
    if (section === "depots" && mainEl) depotsScroll = mainEl.scrollTop;
    selectSection?.(next);
  }

  // Back from another section restores the Depots scroll and hands focus to
  // its selector; folds live in the bound maps and survive on their own.
  // Timers takes over only lost focus (an unmounted Crew count): a surviving
  // section tab keeps the focus it was opened with.
  let shownSection: LinesSection | undefined;
  $effect(() => {
    const next = section;
    const prev = shownSection;
    shownSection = next;
    if (prev === undefined || prev === next) return;
    void tick().then(() => {
      if (!mainEl) return;
      mainEl.scrollTop = next === "depots" ? depotsScroll : 0;
      const a = document.activeElement;
      if (next === "depots" && (!a || a === document.body || mainEl.contains(a))) depotsBtn?.focus({ preventScroll: true });
      if (next === "timers" && (!a || a === document.body)) mainEl.querySelector<HTMLElement>("#timers-title")?.focus({ preventScroll: true });
    });
  });

  // Opening a crew terminal moves focus into it; on a phone it replaces the
  // list, so the list scroll is kept and restored. Closing hands focus back
  // to the member's Terminal peek (or the Crew card if the row is gone).
  const readerName = $derived(section === "crew" ? (lineReader?.name ?? "") : "");
  let shownReader = "";
  let crewScroll = 0;
  $effect.pre(() => {
    const next = readerName;
    const prev = shownReader;
    shownReader = next;
    if (prev === next) return;
    if (!prev && mainEl) crewScroll = mainEl.scrollTop;
    if (!next && section !== "crew") return;
    void tick().then(() => {
      if (!mainEl) return;
      if (next) {
        if (!wide) mainEl.scrollTop = 0;
        mainEl.querySelector<HTMLElement>("#crew-reader-title")?.focus({ preventScroll: true });
        return;
      }
      if (!wide) mainEl.scrollTop = crewScroll;
      const row = [...mainEl.querySelectorAll<HTMLElement>("[data-crew-peek]")].find((el) => el.dataset.crewPeek === prev);
      const target = row ?? mainEl.querySelector<HTMLElement>("#crew-title");
      target?.focus({ preventScroll: true });
      row?.scrollIntoView({ block: "nearest" });
    });
  });

  onMount(() => {
    if (!focusID) return;
    void tick().then(() => {
      const row = [...(mainEl?.querySelectorAll<HTMLElement>("[data-row]") ?? [])].find((el) => el.dataset.id === focusID);
      row?.focus({ preventScroll: true });
      row?.scrollIntoView({ block: "nearest" });
      onFocusRestored?.();
    });
  });
  const lines = $derived(home?.lines ?? []);

  // Landing rows can vanish between refreshes. If the focused one did, hand
  // focus to the depot's fold (or the depot itself) instead of dropping to <body>.
  let landedFocusDepot = "";
  function trackLandedFocus() {
    const el = document.activeElement as HTMLElement | null;
    landedFocusDepot = el && mainEl?.contains(el) ? (el.closest<HTMLElement>("[data-landed]")?.dataset.landed ?? "") : "";
  }
  $effect(() => {
    void lines;
    const depot = landedFocusDepot;
    if (!depot) return;
    void tick().then(() => {
      const a = document.activeElement;
      if (a && a !== document.body) return;
      const sec = [...(mainEl?.querySelectorAll<HTMLElement>("section.depot") ?? [])].find((el) => el.dataset.depot === depot);
      (sec?.querySelector<HTMLElement>(".landed-fold") ?? sec)?.focus({ preventScroll: true });
    });
  });
  function newestLanding(items: { landed_at: string }[]): string {
    let best = Number.NaN;
    for (const l of items) {
      const t = Date.parse(l.landed_at);
      if (!Number.isNaN(t) && !(t <= best)) best = t;
    }
    return Number.isNaN(best) ? "" : landedAge(new Date(best).toISOString());
  }
  const quota = $derived(home?.quota ?? []);

  const hotQuotaCount = $derived(
    quota.filter((q) => quotaTone(q) !== "idle").length,
  );
  const quotaHot = $derived(hotQuotaCount > 0);
  const quotaExpanded = $derived(quotaManual ?? quotaShouldAutoExpand(quota));
  const hasMeasuredQuota = $derived(
    quota.some((q) => q.used_pct !== undefined),
  );
  const maxQuotaPct = $derived(
    quota.reduce(
      (max, q) =>
        q.used_pct === undefined ? max : Math.max(max, Math.round(q.used_pct)),
      0,
    ),
  );

  function badgeText(badge: LineBadge): string {
    switch (badge) {
      case "your_turn":
        return tr("mini.status_your_turn");
      case "held":
        return tr("mini.status_held");
      default:
        return tr(`mini.lines_badge_${badge}`);
    }
  }

  function landedAge(at: string): string {
    const seconds = Math.floor((now - Date.parse(at)) / 1000);
    return Number.isFinite(seconds) ? formatDuration(Math.max(0, seconds), tr) : "";
  }

  function shortBeadID(id: string, depot: string): string {
    const prefix = `${depot}-`;
    return depot !== "" && id.startsWith(prefix) ? id.slice(prefix.length) : id;
  }
</script>

{#snippet beadRow(id: string, title: string, state = "", age = "", depot = "")}
  <button type="button" class="bead-row" data-row data-id={id} onclick={() => openDetail(id)}>
    {#if state}<StatusDot tone={state === "run" ? "run" : state === "wait" ? "wait" : state === "fault" ? "fault" : "idle"} {tr} />{/if}
    <span class="bead-id">{shortBeadID(id, depot)}</span>
    <span class="bead-title">{title || id}</span>
    {#if age}<span class="bead-age">{age}</span>{/if}
  </button>
{/snippet}

{#snippet badges(badges: (LineBadge | null)[] | null | undefined, small: boolean)}
  {#each badges ?? [] as badge (badge)}
    {#if badge}
      <span
        class="badge"
        class:small
        class:badge-wait={badge === "your_turn"}
        class:badge-fault={badge === "held"}>{badgeText(badge)}</span>
    {/if}
  {/each}
{/snippet}

<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<main class="content wide list-region" class:crew-reading={!!readerName} bind:this={mainEl} in:fade={{ duration: fadeDuration }} onkeydown={(e) => listKeys(e, onHelp)} onfocusin={trackLandedFocus}>
  {#if selectSection}
    <nav class="sections" aria-label={tr("mini.lines_sections")}>
      <button type="button" class="section-btn" bind:this={depotsBtn} aria-current={section === "depots" ? "true" : undefined} onclick={() => pickSection("depots")}>
        <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2Z" /></svg>{tr("mini.lines_depots")}
      </button>
      <button type="button" class="section-btn" aria-current={section === "crew" ? "true" : undefined} onclick={() => pickSection("crew")}>
        <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M9 11a3.5 3.5 0 1 0 0-7 3.5 3.5 0 0 0 0 7Zm-6 9a6 6 0 0 1 12 0M16 4.5a3.5 3.5 0 0 1 0 6.5M18 14.5a6 6 0 0 1 3 5.5" /></svg>{tr("mini.crew")}
      </button>
      <button type="button" class="section-btn" aria-current={section === "timers" ? "true" : undefined} onclick={() => pickSection("timers")}>
        <svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="13" r="8" /><path d="M12 9v4l2 2M9 2h6" /></svg>{tr("mini.timers")}
      </button>
    </nav>
  {/if}
  {#if section === "crew"}
    <CrewView roster={crew?.roster} loading={crew?.loading ?? false} stale={crew?.issue === "offline"} error={!!crew?.issue} {now} {lang} {tr} {timers} {showTimers} focusMember={crewFocus} onFocusRestored={onCrewFocused}
      reader={lineReader} {onCloseReader} />
  {:else if section === "timers" && timers}
    <TimersView {timers} {now} {lang} {tr} />
  {:else if !home}
    {#if !error}
      <div class="empty-card" role="status">{tr("mini.loading")}</div>
    {/if}
  {:else}
    <div class="lines-layout" class:has-quota={quota.length > 0}>
    {#if quota.length > 0}
      <section class="quota-strip" aria-label={tr("mini.quota_title")}>
        <button
          type="button"
          class="quota-head"
          aria-expanded={quotaExpanded}
          onclick={() => { quotaManual = !quotaExpanded; }}>
          <span class="quota-title">{tr("mini.quota_title")}</span>
          <span class="quota-summary" class:quota-warn={quotaHot}>
            {#if hotQuotaCount > 0}{hotQuotaCount}/{quota.length} · {/if}{hasMeasuredQuota ? `${maxQuotaPct}%` : "—"}
          </span>
          <span class="quota-chev" aria-hidden="true">{quotaExpanded ? "▾" : "▸"}</span>
        </button>
        {#if quotaExpanded}
          <div class="quota-list">
            {#each quota as q, i (`${q.provider}:${q.label}:${i}`)}
              {@const tone = quotaTone(q)}
              {@const resetText = q.resets_at ? defaultCountdown(q.resets_at, now, lang) : ""}
              <div class="quota-row">
                <div class="quota-meta">
                  <span class="quota-name">{q.provider}{#if q.label} · {q.label}{/if}</span>
                  <span
                    class="quota-pct"
                    class:pct-wait={tone === "wait"}
                    class:pct-fault={tone === "fault"}>{q.used_pct !== undefined ? `${Math.round(q.used_pct)}%` : "—"}</span>
                </div>
                {#if q.used_pct !== undefined}
                  <div class="quota-track" aria-hidden="true">
                    <div
                      class="quota-fill"
                      class:fill-wait={tone === "wait"}
                      class:fill-fault={tone === "fault"}
                      style={`width:${Math.min(100, Math.max(0, q.used_pct))}%`}></div>
                    {#if q.target_pct !== undefined}
                      <div
                        class="quota-target"
                        style={`left:${Math.min(100, Math.max(0, q.target_pct))}%`}></div>
                    {/if}
                  </div>
                {/if}
                {#if resetText || q.target_pct !== undefined || q.burned_by?.length}
                  <div class="quota-sub">
                    {#if q.target_pct !== undefined}
                      <span>{tr("mini.quota_target", { pct: Math.round(q.target_pct) })}</span>
                    {/if}
                    {#if resetText}
                      <span>{tr("mini.quota_resets", { when: resetText })}</span>
                    {/if}
                    {#if q.burned_by?.length}
                      {#if tone === "fault"}
                        <span class="quota-burned">{tr("mini.quota_burned_by", { by: q.burned_by.join(", ") })}</span>
                      {:else}
                        <span>{tr("mini.quota_used_by", { by: q.burned_by.join(", ") })}</span>
                      {/if}
                    {/if}
                  </div>
                {/if}
              </div>
            {/each}
          </div>
        {/if}
      </section>
    {/if}

    <div class="depots">
    {#if !lines.length}
      <div class="empty-card" role="status">{tr("mini.lines_empty")}</div>
    {:else}
      {#each lines as line (line.depot)}
        <section class="depot" data-depot={line.depot} tabindex="-1">
          <header class="depot-head">
            <span class="depot-name">{line.depot}</span>
            {#if line.seats?.capped}
              <span class="eta-pill seats-pill">
                {#if line.seats.taken > 0}<i class="run-dot" aria-hidden="true"></i>{/if}
                {tr("mini.lines_seats", { taken: line.seats.taken, limit: line.seats.limit })}
              </span>
            {/if}
          </header>
          {#if line.badges?.length}
            <div class="badges">{@render badges(line.badges, false)}</div>
          {/if}

          {#each line.stages ?? [] as stage, i (`${stage.stage}:${stage.flow ?? ""}:${stage.group ?? ""}:${i}`)}
            <div class="stage" class:manual={stage.human}>
              <div class="stage-head">
                <span class="stage-name">{stage.stage}{#if stage.flow}<span class="stage-flow"> · {stage.flow}</span>{/if}</span>
                <span class="stage-open">{stage.open}</span>
                {#if stage.group || stage.limit !== undefined}
                  <span
                    class="stage-route"
                    class:route-full={stage.limit !== undefined && (stage.limit === 0 || (stage.taken ?? 0) >= stage.limit)}>
                    {stage.group ?? ""}{#if stage.group && stage.limit !== undefined} · {/if}{#if stage.limit !== undefined}{stage.taken ?? 0}/{stage.limit}{/if}
                  </span>
                {/if}
                {@render badges(stage.badges, true)}
              </div>
              {#each stage.beads ?? [] as bead (bead.id)}
                {@render beadRow(bead.id, bead.title, bead.state, "", line.depot)}
              {/each}
            </div>
          {/each}

          {#if (line.backlog?.count ?? 0) > 0}
            <button
              type="button"
              class="backlog-fold"
              aria-expanded={expanded[line.depot] ?? false}
              onclick={() => { expanded[line.depot] = !(expanded[line.depot] ?? false); }}>
              {tr("mini.lines_backlog", { count: line.backlog.count })}<span aria-hidden="true">{expanded[line.depot] ? " ▾" : " ▸"}</span>
            </button>
            {#if expanded[line.depot]}
              {#each line.backlog.beads ?? [] as bead (bead.id)}
                {@render beadRow(bead.id, bead.title, bead.state, "", line.depot)}
              {/each}
            {/if}
          {/if}

          {#if line.landings?.length}
            {@const open = landings[line.depot] ?? false}
            {@const newest = newestLanding(line.landings)}
            <div class="landed" data-landed={line.depot}>
              <button
                type="button"
                class="landed-fold"
                aria-expanded={open}
                onclick={() => { landings[line.depot] = !open; }}>
                <span class="landed-label">{tr("mini.lines_landed_24h")}</span>
                <span class="landed-count">{line.landings.length}</span>
                {#if newest}<span class="landed-newest">{tr("mini.lines_landed_newest", { age: newest })}</span>{/if}
                <span class="landed-chev" aria-hidden="true">{open ? "▾" : "▸"}</span>
              </button>
              {#if open}
                {#each line.landings as landing (landing.bead)}
                  {@render beadRow(landing.bead, landing.title, "", landedAge(landing.landed_at), line.depot)}
                {/each}
              {/if}
            </div>
          {/if}
        </section>
      {/each}
    {/if}
    </div>
    </div>
  {/if}
</main>

<style>
  .sections {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 4px;
    padding: 4px;
    border: 1px solid var(--border-dim);
    border-radius: 11px;
    background: var(--surface);
    flex-shrink: 0;
  }

  .section-btn {
    min-height: 44px;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 7px;
    padding: 8px 12px;
    border: 1px solid transparent;
    border-radius: 8px;
    background: transparent;
    color: var(--text-2);
    font: 600 13.5px var(--sans);
    cursor: pointer;
  }

  .section-btn svg {
    width: 17px;
    height: 17px;
    stroke: currentColor;
    stroke-width: 1.8;
    fill: none;
    stroke-linecap: round;
    stroke-linejoin: round;
    flex-shrink: 0;
  }

  .section-btn[aria-current="true"] {
    background: var(--surface-active);
    border-color: var(--border);
    color: var(--text);
  }

  .section-btn:focus-visible { outline: 2px solid var(--focus-ring); outline-offset: 1px; }

  /* A phone reader is full screen: its Back to Crew replaces the switch. */
  .crew-reading .sections { display: none; }

  @media (min-width: 821px) {
    .sections {
      grid-template-columns: repeat(3, max-content);
      align-self: flex-start;
    }
    .crew-reading .sections { display: grid; }
  }

  .quota-strip {
    background: var(--surface);
    border: 1px solid var(--border-dim);
    border-radius: 11px;
    padding: 4px 12px;
    display: flex;
    flex-direction: column;
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .quota-head {
    width: 100%;
    min-height: 44px;
    display: flex;
    align-items: center;
    gap: 8px;
    border: 0;
    background: transparent;
    color: inherit;
    font: inherit;
    padding: 4px 0;
    cursor: pointer;
    text-align: left;
  }

  .quota-title {
    font-size: 12.5px;
    font-weight: 620;
  }

  .quota-summary {
    margin-left: auto;
    font-family: var(--mono);
    font-size: 12px;
    color: var(--text-2);
  }

  .quota-summary.quota-warn {
    color: var(--wait-text);
  }

  .quota-chev {
    font-size: 11px;
    color: var(--muted);
  }

  .quota-list {
    display: flex;
    flex-direction: column;
    gap: 8px;
    padding: 4px 0 8px;
    border-top: 1px solid var(--border-dim);
  }

  .quota-row {
    display: flex;
    flex-direction: column;
    gap: 4px;
  }

  .quota-meta {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: 8px;
  }

  .quota-name {
    font-size: 12px;
    color: var(--text-2);
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .quota-pct {
    font-family: var(--mono);
    font-size: 11px;
    color: var(--text-2);
    flex-shrink: 0;
  }

  .quota-pct.pct-wait { color: var(--wait-text); }
  .quota-pct.pct-fault { color: var(--fault-text); }

  .quota-track {
    position: relative;
    height: 5px;
    border-radius: 99px;
    background: var(--surface-2);
    overflow: hidden;
  }

  .quota-fill {
    height: 100%;
    border-radius: 99px;
    background: var(--dot-now-idle);
  }

  .quota-fill.fill-wait { background: var(--wait); }
  .quota-fill.fill-fault { background: var(--fault); }

  .quota-target {
    position: absolute;
    top: 0;
    bottom: 0;
    width: 1.5px;
    background: var(--text);
    opacity: 0.45;
  }

  .quota-sub {
    display: flex;
    flex-wrap: wrap;
    gap: 4px 10px;
    min-width: 0;
    overflow-wrap: anywhere;
    font-family: var(--mono);
    font-size: 12px;
    font-variant-numeric: tabular-nums;
    color: var(--muted);
  }

  .quota-burned {
    color: var(--fault-text);
  }

  .depot {
    background: var(--surface);
    border: 1px solid var(--border-dim);
    border-radius: 11px;
    padding: 10px 12px;
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .depot-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
  }

  .depot-name {
    font-size: 13.5px;
    font-weight: 620;
    overflow-wrap: anywhere;
  }

  .seats-pill {
    display: inline-flex;
    align-items: center;
    gap: 6px;
  }

  .run-dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: var(--run);
    box-shadow: 0 0 0 3px rgba(76, 195, 138, 0.18);
    flex-shrink: 0;
  }

  .badges {
    display: flex;
    flex-wrap: wrap;
    gap: 4px;
  }

  .badge {
    font-family: var(--mono);
    font-size: 10.5px;
    color: var(--text-2);
    background: var(--surface-2);
    border: 1px solid var(--border);
    padding: 2px 7px;
    border-radius: 5px;
    white-space: nowrap;
  }

  .badge.small {
    font-size: 10px;
    padding: 1px 6px;
  }

  .badge-wait {
    color: var(--wait-text);
    border-color: rgba(211, 96, 47, 0.55);
    background: rgba(211, 96, 47, 0.14);
  }

  .badge-fault {
    color: var(--fault-text);
    border-color: rgba(229, 103, 90, 0.55);
    background: rgba(229, 103, 90, 0.14);
  }

  .stage {
    border-left: 2px solid var(--border-strong);
    padding-left: 9px;
    display: flex;
    flex-direction: column;
    gap: 5px;
    min-width: 0;
  }

  .stage.manual { border-left-style: dashed; }

  .stage-head {
    display: flex;
    align-items: center;
    gap: 6px;
    flex-wrap: wrap;
  }

  .stage-name {
    font-size: 12.5px;
    font-weight: 560;
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .stage-flow {
    color: var(--muted);
    font-weight: 500;
  }

  .stage-open {
    font-family: var(--mono);
    font-size: 11px;
    color: var(--muted);
  }

  .stage-route {
    font-family: var(--mono);
    font-size: 10.5px;
    color: var(--text-2);
    background: var(--surface-inset);
    border: 1px solid var(--border-dim);
    border-radius: 5px;
    padding: 1px 6px;
    max-width: 100%;
    overflow-wrap: anywhere;
  }

  .stage-route.route-full {
    color: var(--wait-text);
    border-color: rgba(211, 96, 47, 0.45);
  }

  .bead-row {
    width: 100%;
    min-height: 44px;
    display: flex;
    align-items: flex-start;
    gap: 7px;
    text-align: left;
    background: var(--surface-inset);
    border: 1px solid var(--border-dim);
    border-radius: 8px;
    padding: 10px 10px;
    color: inherit;
    font: inherit;
    cursor: pointer;
  }

  .bead-row:active { background: var(--surface-press); }

  .bead-id {
    font-family: var(--mono);
    font-size: 12px;
    color: var(--muted);
    white-space: nowrap;
    flex-shrink: 0;
  }

  .bead-title {
    font-size: 12.5px;
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .bead-age {
    font-family: var(--mono);
    font-size: 10.5px;
    color: var(--muted);
    margin-left: auto;
    white-space: nowrap;
    flex-shrink: 0;
  }

  .backlog-fold {
    width: 100%;
    min-height: 44px;
    font-family: var(--mono);
    font-size: 12px;
    color: var(--text-2);
    background: var(--surface-2);
    border: 1px dashed var(--border-strong);
    border-radius: 8px;
    padding: 9px 10px;
    cursor: pointer;
  }

  .landed {
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .landed-fold {
    width: 100%;
    min-height: 44px;
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 2px 8px;
    text-align: left;
    font-family: var(--mono);
    font-size: 12px;
    color: var(--text-2);
    background: transparent;
    border: 1px solid var(--border-dim);
    border-radius: 8px;
    padding: 6px 10px;
    cursor: pointer;
  }

  .landed-count { color: var(--text); }
  .landed-newest { color: var(--muted); }
  .landed-chev { margin-left: auto; font-size: 11px; color: var(--muted); }

  .lines-layout,
  .depots {
    display: flex;
    flex-direction: column;
    gap: 7px;
    min-width: 0;
  }

  .depot { min-width: 0; align-self: stretch; }
  .depot:focus-visible { outline: 2px solid var(--focus-ring); outline-offset: 2px; }

  @media (min-width: 821px) {
    .depots {
      display: grid;
      grid-template-columns: repeat(2, minmax(0, 1fr));
      align-items: start;
      gap: 10px;
    }
    .depots > .empty-card { grid-column: 1 / -1; }
  }

  @media (min-width: 1190px) {
    .lines-layout.has-quota {
      display: grid;
      grid-template-columns: minmax(260px, 320px) minmax(0, 1fr);
      align-items: start;
      gap: 12px;
    }
    .quota-strip { position: sticky; top: 0; }
    .lines-layout.has-quota > .depots { grid-column: 2; }
    .lines-layout.has-quota > .quota-strip { grid-column: 1; grid-row: 1; }
  }
</style>
