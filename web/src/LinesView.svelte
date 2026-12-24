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
    const returningToMember = next === "crew" && crewFocus;
    void tick().then(() => {
      if (!mainEl) return;
      if (!returningToMember) mainEl.scrollTop = next === "depots" ? depotsScroll : 0;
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

  function openParcel(id: string) {
    if (mainEl) depotsScroll = mainEl.scrollTop;
    openDetail(id);
  }

  onMount(() => {
    if (!focusID) return;
    void tick().then(() => {
      if (!mainEl) return;
      mainEl.scrollTop = depotsScroll;
      const row = [...mainEl.querySelectorAll<HTMLElement>("[data-row]")].find((el) => el.dataset.id === focusID);
      (row ?? depotsBtn)?.focus({ preventScroll: true });
      (row ?? depotsBtn)?.scrollIntoView({ block: "nearest" });
      onFocusRestored?.();
    });
  });
  const lines = $derived(home?.lines ?? []);

  // A refresh can remove a row, its fold or the entire depot.
  $effect.pre(() => {
    void lines;
    const active = document.activeElement;
    const depot = active?.closest<HTMLElement>("[data-depot]");
    if (!depot || !mainEl?.contains(depot)) return;
    const fold = active?.closest("[data-landed]") ? ".landed-fold" : active?.closest(".backlog") ? ".backlog-fold" : undefined;
    void tick().then(() => {
      if (!mainEl || document.activeElement !== document.body) return;
      const button = fold && depot.querySelector<HTMLElement>(fold);
      (depot.isConnected ? button ?? depot : depotsBtn)?.focus();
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
  <button type="button" class="bead-row" data-row data-id={id} onclick={() => openParcel(id)}>
    <span class="bead-meta">
      {#if state}<StatusDot tone={state} {tr} />{/if}
      <span class="bead-id">{shortBeadID(id, depot)}</span>
      {#if age}<span class="bead-age">{age}</span>{/if}
    </span>
    <span class="bead-title">{title || id}</span>
  </button>
{/snippet}

{#snippet badges(badges: (LineBadge | null)[] | null | undefined)}
  {#each badges ?? [] as badge (badge)}
    {#if badge}
      <span
        class="badge"
        class:badge-wait={badge === "your_turn" || badge === "waits"}
        class:badge-fault={badge === "held" || badge === "paused"}>{badgeText(badge)}</span>
    {/if}
  {/each}
{/snippet}

<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<main class="content wide list-region" class:crew-reading={!!readerName} bind:this={mainEl} in:fade={{ duration: fadeDuration }} onkeydown={(e) => listKeys(e, onHelp)}>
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
    <div class="lines-layout">
    {#if home.compute && (home.compute.held > 0 || home.compute.waiting > 0)}
      <section class="compute">
        <h3>{tr("mini.compute")}</h3>
        <div class="compute-counts">
          <span>{tr("mini.compute_held", { count: home.compute.held })}</span>
          <span class:quota-warn={home.compute.waiting > 0}>{tr("mini.compute_waiting", { count: home.compute.waiting })}</span>
        </div>
      </section>
    {/if}
    {#if quota.length > 0}
      <section class="quota-strip" aria-label={tr("mini.quota_title")}>
        <button
          type="button"
          class="quota-head"
          aria-expanded={quotaExpanded}
          onclick={() => { quotaManual = !quotaExpanded; }}>
          <span class="quota-title">{tr("mini.quota_title")}</span>
          <span class="quota-summary" class:quota-warn={quotaHot}>
            {#if quotaHot}<span>{tr("mini.quota_hot", { count: hotQuotaCount, total: quota.length })}</span>{/if}
            <span>{hasMeasuredQuota ? tr("mini.quota_used", { pct: maxQuotaPct }) : tr("mini.quota_missing")}</span>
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
                  <span class="quota-name">{[q.provider, q.label].filter(Boolean).join(" · ")}</span>
                  <span
                    class="quota-pct"
                    class:pct-wait={tone === "wait"}
                    class:pct-fault={tone === "fault"}>
                    {#if tone === "fault"}<span>{tr("mini.quota_exhausted")}</span>{/if}
                    <span>{q.used_pct !== undefined ? tr("mini.quota_used", { pct: Math.round(q.used_pct) }) : tr("mini.quota_missing")}</span>
                  </span>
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
        {@const extra = line.badges?.filter((badge) => !line.stages?.some((stage) => stage.badges?.includes(badge)))}
        <section class="depot" data-depot={line.depot} tabindex="-1">
          <header class="depot-head">
            <h2>{line.depot}</h2>
            {#if line.seats}
              <span class="seats" class:full={line.seats.capped && line.seats.taken >= line.seats.limit}>
                {line.seats.capped ? tr("mini.lines_seats", { taken: line.seats.taken, limit: line.seats.limit }) : tr("mini.lines_uncapped")}
              </span>
            {/if}
          </header>
          {#if extra?.length}
            <div class="badges">{@render badges(extra)}</div>
          {/if}

          {#each line.stages ?? [] as stage, i (`${stage.stage}:${stage.flow ?? ""}:${stage.group ?? ""}:${i}`)}
            <div class="stage" class:manual={stage.human}>
              <div class="stage-head">
                <h3>{stage.stage}</h3>
                <span class="stage-open">{tr("mini.lines_open", { count: stage.open })}</span>
                {@render badges(stage.badges)}
              </div>
              {#if stage.flow || stage.route_name || stage.group || stage.limit !== undefined}
                <div class="stage-route">
                  {[stage.flow, stage.route_name || stage.group].filter(Boolean).join(" · ")}
                  {#if stage.limit !== undefined}
                    <span class:full={stage.limit === 0 || (stage.taken !== undefined && stage.taken >= stage.limit)}>
                      {stage.taken ?? "—"}/{stage.limit}
                    </span>
                  {/if}
                </div>
              {/if}
              {#if stage.model_family || stage.route_model || stage.route_avoid || stage.route_prefer}
                <div class="route-chips">
                  {#if stage.model_family}
                    <span>{tr("mini.lines_family", { family: stage.model_family })}</span>
                  {:else if stage.route_model}
                    <span>{tr("mini.lines_model", { model: stage.route_model })}</span>
                  {/if}
                  {#if stage.route_avoid}
                    <span>{tr("mini.lines_avoid", { rule: stage.route_avoid })}</span>
                  {/if}
                  {#if stage.route_prefer}
                    <span>{tr("mini.lines_prefer", { count: stage.route_prefer })}</span>
                  {/if}
                </div>
              {/if}
              {#each stage.beads ?? [] as bead (bead.id)}
                {@render beadRow(bead.id, bead.title, bead.state, "", line.depot)}
              {/each}
            </div>
          {/each}

          {#if (line.backlog?.count ?? 0) > 0}
            <div class="backlog">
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
            </div>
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
  main.content {
    gap: 16px;
    padding-block: 0 20px;
    overflow-wrap: anywhere;
    font-variant-numeric: tabular-nums;
  }
  .crew-reading { padding-top: 12px; }
  .sections {
    display: grid;
    grid-template-columns: repeat(3, auto);
    gap: 4px;
    border-bottom: 1px solid var(--border);
    flex: none;
  }
  button {
    background: transparent;
    border: 0;
    color: var(--secondary);
    font: 600 .9375rem/1.4 var(--sans);
    cursor: pointer;
    text-align: left;
  }
  .section-btn {
    display: flex;
    align-items: center;
    justify-content: center;
    gap: 6px;
    padding: 12px 4px;
    border-bottom: 3px solid transparent;
    text-align: center;
  }
  .section-btn svg {
    width: 18px;
    height: 18px;
    stroke: currentColor;
    stroke-width: 1.8;
    fill: none;
    stroke-linecap: round;
    stroke-linejoin: round;
    flex: none;
  }
  .section-btn[aria-current] { color: var(--accent); border-color: currentColor; }
  .section-btn:focus-visible { outline-offset: -3px; }
  .crew-reading .sections { display: none; }
  @media (max-width: 23rem) {
    .section-btn svg { display: none; }
    .section-btn { padding-inline: 0; font-size: .875rem; }
  }
  @media (min-width: 821px) {
    .sections { grid-template-columns: repeat(3, minmax(9rem, max-content)); }
    .crew-reading .sections { display: grid; }
  }

  .lines-layout, .depots, .quota-list {
    display: grid;
    gap: 16px;
    min-width: 0;
    grid-template-columns: minmax(0, 1fr);
  }
  .compute, .quota-strip, .depot {
    background: var(--paper);
    border: 1px solid var(--border);
    border-radius: 16px;
    padding: 4px 16px;
    min-width: 0;
  }
  .compute, .compute-counts {
    display: flex;
    align-items: baseline;
    flex-wrap: wrap;
    gap: 4px 12px;
  }
  .compute {
    padding-block: 14px;
    font-size: .875rem;
    font-weight: 600;
    font-variant-numeric: tabular-nums;
    color: var(--text-2);
  }
  .quota-head, .backlog-fold, .landed-fold {
    width: 100%;
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 4px 8px;
    padding: 10px 0;
  }
  .quota-title { flex: none; font-size: 1.0625rem; color: var(--main); }
  .quota-head { flex-wrap: nowrap; }
  .quota-pct, .quota-summary { display: flex; flex-wrap: wrap; gap: 2px 12px; }
  .quota-summary { text-align: right; margin-left: auto; justify-content: flex-end; font-size: .875rem; }
  .quota-list {
    grid-template-columns: repeat(auto-fit, minmax(min(100%, 18rem), 1fr));
    gap: 12px 24px;
    border-top: 1px solid var(--border);
    padding: 12px 0;
    font-size: .875rem;
  }
  .quota-meta, .quota-sub, .depot-head, .stage-head, .badges, .bead-meta {
    display: flex;
    align-items: baseline;
    flex-wrap: wrap;
    gap: 4px 10px;
  }
  .quota-meta, .depot-head { justify-content: space-between; font-weight: 650; }
  .quota-sub { margin-top: 4px; color: var(--secondary); }
  .quota-track {
    position: relative;
    height: 7px;
    margin: 8px 0;
    border-radius: 6px;
    background: var(--border);
    overflow: hidden;
  }
  .quota-fill { height: 100%; background: var(--accent); }
  .fill-wait { background: var(--wait); }
  .fill-fault { background: var(--fault); }
  .quota-target {
    position: absolute;
    inset-block: 0;
    width: 2px;
    background: var(--main);
    box-shadow: 0 0 0 1px var(--paper);
  }

  /* At most two columns. Reserve a readable measure for each depot. */
  .depots {
    grid-template-columns: repeat(auto-fit, minmax(min(100%, max(26rem, 45%)), 1fr));
    align-items: start;
  }
  .depot-head { padding-block: 10px; }
  h2, h3 { margin: 0; line-height: 1.35; }
  h2 { font-size: 1.25rem; }
  h3 { font-size: 1.0625rem; }
  .compute h3 { margin-right: auto; color: var(--main); }
  .seats, .stage-open, .stage-route, .bead-meta, .landed-newest {
    color: var(--secondary);
    font-size: .875rem;
    font-weight: 500;
  }
  .badges { padding-bottom: 12px; }
  .badge {
    font-size: .875rem;
    font-weight: 650;
    color: var(--secondary);
  }
  .quota-warn, .pct-wait, .badge-wait, .full { color: var(--wait-text); }
  .pct-fault, .quota-burned, .badge-fault { color: var(--fault-text); }
  .stage, .backlog, .landed { border-top: 1px solid var(--border); }
  .stage { padding: 12px 0 4px; }
  .stage-head { border-left: 3px solid var(--accent); padding-left: 8px; }
  .manual .stage-head { border-left-style: dashed; }
  .stage-route { margin-top: 4px; overflow-wrap: anywhere; }
  .stage-route span { margin-left: 4px; }
  .route-chips {
    display: flex;
    flex-wrap: wrap;
    gap: 4px;
    margin-top: 6px;
    font-size: .8125rem;
    color: var(--secondary);
  }
  .route-chips span {
    overflow-wrap: anywhere;
    padding: 2px 6px;
    background: var(--selected);
    border-radius: 6px;
  }
  .bead-row {
    display: block;
    width: 100%;
    padding: 10px 0;
    border-radius: 6px;
    color: var(--main);
    font-size: 1rem;
  }
  .bead-row:active, .bead-row:focus-visible { background: var(--selected); }
  .bead-meta { margin-bottom: 2px; }
  .bead-id { font-family: var(--mono); }
  .bead-age, .backlog-fold span, .landed-chev { margin-left: auto; }
</style>
