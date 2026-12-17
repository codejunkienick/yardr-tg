<script lang="ts">
  import { onMount, type Snippet, tick } from "svelte";
  import { fade } from "svelte/transition";
  import { type Filter, formatDuration, type Home, type Parcel, parcelStatus, type SortMode, type Translate, visibleParcels } from "./api";
  import { captureRowAnchor, listKeys, type RowAnchor, restoreRowAnchor } from "./listKeys";
  import StatusDot from "./StatusDot.svelte";

  interface Props {
    home?: Home;
    now: number;
    lang: string;
    filter: Filter;
    sort: SortMode;
    error: boolean;
    fadeDuration: number;
    tr: Translate;
    refresh?: Snippet;
    yardMeta: string;
    /** Parcel last opened; bindable so a later split view can drive it. */
    selectedID?: string;
    sortOpen?: boolean;
    focusID?: string;
    scrollTop?: number;
    /** Age of the retained queue snapshot while a reader owns refresh. */
    queueLabel?: string;
    /** A home read is in flight: focus waits for it so a removed row is not targeted. */
    pending?: boolean;
    selectFilter: (filter: Filter) => void;
    selectSort: (sort: SortMode) => void;
    openDetail: (id: string) => void;
    onHelp: () => void;
    onFocusRestored?: () => void;
    onScrollChange?: (top: number) => void;
  }

  let {
    home, now, lang, filter, sort, error, fadeDuration, tr, refresh, yardMeta,
    selectedID = $bindable(""), sortOpen = $bindable(false),
    focusID = "", scrollTop = 0, queueLabel = "", pending = false,
    selectFilter, selectSort, openDetail, onHelp, onFocusRestored, onScrollChange,
  }: Props = $props();
  const filters: Filter[] = ["in_transit", "your_turn", "moving", "held"];
  const sorts: SortMode[] = ["attention", "eta"];
  const items = $derived(visibleParcels(home?.parcels, filter, sort));
  const blocking = $derived(home?.counts?.blocking_asks ?? 0);
  let listEl = $state<HTMLElement>();
  let sortBtn = $state<HTMLButtonElement>();
  let sortMenu = $state<HTMLElement>();
  let wasOpen = false;

  onMount(() => {
    void tick().then(() => {
      if (listEl && scrollTop > 0) listEl.scrollTop = scrollTop;
    });
    return () => {
      sortOpen = false;
    };
  });

  // Return focus to the parcel last opened, on remount and when a reader beside
  // the list closes. A row hidden by a filter or gone from the snapshot yields
  // to the first row shown at the kept scroll, then to the active filter.
  $effect(() => {
    const id = focusID;
    if (!id || !home || pending) return;
    void items;
    void tick().then(() => {
      if (!listEl || focusID !== id) return;
      const rows = [...listEl.querySelectorAll<HTMLElement>("[data-row]")];
      const top = listEl.getBoundingClientRect().top;
      const target = rows.find((row) => row.dataset.id === id) ??
        rows.find((row) => row.getBoundingClientRect().bottom > top) ??
        listEl.parentElement?.querySelector<HTMLElement>(".fbtn[aria-pressed='true']");
      target?.focus({ preventScroll: true });
      if (target?.hasAttribute("data-row")) target.scrollIntoView({ block: "nearest" });
      onFocusRestored?.();
    });
  });

  // Back, Esc and choosing all close the chooser; focus returns to its button.
  $effect(() => {
    if (wasOpen && !sortOpen) void tick().then(() => sortBtn?.focus({ preventScroll: true }));
    wasOpen = sortOpen;
  });

  // An event refresh swaps the queue under a focused row: capture the row
  // and its scrollport offset before the DOM applies, re-anchor after.
  let anchor: RowAnchor | null = null;

  $effect.pre(() => {
    void items;
    anchor = captureRowAnchor(listEl);
  });

  $effect(() => {
    void items;
    if (!anchor) return;
    const captured = anchor;
    anchor = null;
    void tick().then(() => restoreRowAnchor(listEl, captured));
  });

  function toTop() {
    if (listEl) listEl.scrollTop = 0;
    onScrollChange?.(0);
  }

  function pickFilter(next: Filter) {
    selectFilter(next);
    toTop();
  }

  function pickSort(next: SortMode) {
    selectSort(next);
    sortOpen = false;
    toTop();
  }

  function outside(e: PointerEvent) {
    if (sortOpen && e.target instanceof Node && !sortMenu?.contains(e.target)) {
      wasOpen = false;
      sortOpen = false;
    }
  }

  function dots(parcel: Parcel) {
    const total = Math.max(1, parcel.stage_dots?.total || 1);
    const current = Math.min(total - 1, Math.max(0, parcel.stage_dots?.current ?? 0));
    return { total, current };
  }

  // The depot is shown when the id does not already start with it.
  function depotOf(parcel: Parcel) {
    return parcel.depot && !parcel.id.startsWith(parcel.depot) ? parcel.depot : "";
  }
</script>

<svelte:window onpointerdown={outside} />

<section class="list-region parcels" in:fade={{ duration: fadeDuration }}>
  <div class="toolbar">
    <div class="heading">
      <h1>{tr("mini.parcels")}</h1>
      {#if queueLabel || yardMeta}<span class="snapshot">{queueLabel || yardMeta}</span>{/if}
    </div>
    <div class="tools">
      <div class="sortmenu" bind:this={sortMenu}>
        <button type="button" class="ctl sort-chooser" bind:this={sortBtn} aria-expanded={sortOpen}
          aria-label={`${tr("mini.sort_by")} · ${tr(`mini.sort_${sort}`)}`} onclick={() => { sortOpen = !sortOpen; }}>
          {tr(`mini.sort_${sort}`)}
          <svg viewBox="0 0 16 16" aria-hidden="true"><path d="m4 6 4 4 4-4"/></svg>
        </button>
        {#if sortOpen}
          <fieldset class="sortopts" aria-label={tr("mini.sort_by")}>
            {#each sorts as id (id)}
              <button type="button" class="ctl" aria-pressed={sort === id} onclick={() => pickSort(id)}>{tr(`mini.sort_${id}`)}</button>
            {/each}
          </fieldset>
        {/if}
      </div>
      {@render refresh?.()}
    </div>
  </div>
  <fieldset class="filters" aria-label={tr("mini.filter_parcels")}>
    {#each filters as id (id)}
      {@const count = home?.counts?.[id] ?? 0}
      <button type="button" class="fbtn" aria-pressed={filter === id} onclick={() => pickFilter(id)}>
        <span class="fcount" class:loud-wait={id === "your_turn" && blocking > 0} class:loud-fault={id === "held" && count > 0}>{count}</span>
        <span class="flabel">{tr(`mini.chip.${id}`)}</span>
      </button>
    {/each}
  </fieldset>
  {#if home?.moves_unavailable}
    <div class="partial-banner" role="status">{tr("mini.moves_unavailable")}</div>
  {/if}
  <!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
  <section class="rows" aria-label={tr("mini.parcels")} bind:this={listEl} onkeydown={(e) => listKeys(e, onHelp)} onscroll={() => onScrollChange?.(listEl?.scrollTop ?? 0)}>
    {#if !home}
      {#if !error}
        <div class="empty-card" role="status">{tr("mini.loading")}</div>
      {/if}
    {:else if !items.length}
      {#if !(filter === "your_turn" && error)}
        <div class="empty-card" role="status">
          {tr(
            filter === "your_turn"
              ? home.moves_unavailable
                ? "mini.your_turn_partial_empty"
                : "mini.no_answers_needed"
              : "mini.empty",
          )}
        </div>
      {/if}
    {:else}
      <div class="head" aria-hidden="true">
        <span class="c-parcel">{tr("mini.col_parcel")}</span>
        <span class="c-stage">{tr("mini.col_stage")}</span>
        <span class="c-status">{tr("mini.col_status")}</span>
        <span class="c-age">{tr("mini.col_age")}</span>
        <span class="c-eta">{tr("mini.col_eta")}</span>
      </div>
      {#each items as parcel (parcel.id)}
        {@const st = parcelStatus(parcel, now, lang, tr)}
        {@const d = dots(parcel)}
        {@const age = parcel.since ? formatDuration(Math.floor((now - Date.parse(parcel.since)) / 1000), tr) : ""}
        {@const depot = depotOf(parcel)}
        <button
          type="button"
          class={["parcel", `k-${st.kind}`]}
          data-row
          data-id={parcel.id}
          title={parcel.title || parcel.id}
          aria-current={selectedID === parcel.id ? "true" : undefined}
          onclick={() => { selectedID = parcel.id; onScrollChange?.(listEl?.scrollTop ?? 0); openDetail(parcel.id); }}
        >
          <span class="state"><StatusDot reason={st.kind} /><span>{st.reason}</span></span>
          <span class="age">{age}</span>
          <span class="title">{parcel.title || parcel.id}</span>
          <span class="context">
            <span class="meta">{#if depot}{depot}{" · "}{/if}<span class="mono">{parcel.id}</span></span>
            <span class="stage">{parcel.stage}</span>
          </span>
          <span class="track" style:--n={d.total} aria-hidden="true">
            {#each { length: d.total } as _, index (index)}
              <i class={["seg", index < d.current ? "past" : index === d.current ? `now-${parcel.state || "idle"}` : ""]}></i>
            {/each}
          </span>
          <span class="sr">{tr("mini.stage_of", { n: d.current + 1, total: d.total })}</span>
          <span class="eta">
            {#if parcel.expected}<span class="label">{tr("mini.col_eta")}{" "}</span>{parcel.expected}{:else}<span class="dash" aria-hidden="true">—</span>{/if}
          </span>
        </button>
      {/each}
    {/if}
  </section>
</section>

<style>
  .parcels {
    flex: 1;
    display: flex;
    flex-direction: column;
    container-type: inline-size;
    overflow: hidden;
    background: var(--paper);
    --gutter: 16px;
  }
  .toolbar, .tools, .filters, .fbtn {
    display: flex;
    align-items: center;
    gap: 8px;
  }
  .toolbar {
    padding: 16px var(--gutter) 8px;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 8px 4px;
  }
  .heading { flex: 1 0 min(7rem, 100%); }
  h1 { font-size: 1.625rem; line-height: 1.2; margin: 0; letter-spacing: -.03em; }
  .tools { margin-left: auto; gap: 4px; max-width: 100%; }
  .snapshot, .parcel, .filters {
    font-size: .875rem;
    font-variant-numeric: tabular-nums;
    color: var(--secondary);
  }
  .snapshot { display: block; margin-top: 4px; }
  fieldset { margin: 0; border: 0; min-width: 0; }
  .filters {
    flex-wrap: wrap;
    padding-inline: calc(var(--gutter) - 8px);
    padding-block: 0;
    gap: 0;
    border-bottom: 1px solid var(--border);
  }
  .fbtn {
    flex: 1 1 auto;
    flex-direction: column;
    justify-content: center;
    align-self: stretch;
    gap: 0;
    background: transparent;
    border: 0;
    border-bottom: 3px solid transparent;
    color: inherit;
    font: 550 .875rem/1.4 var(--sans);
    cursor: pointer;
    padding: 4px;
  }
  .fbtn[aria-pressed="true"] { color: var(--accent); border-color: currentColor; }
  .fcount { font-size: 1rem; font-weight: 700; }
  .fcount.loud-wait { color: var(--wait-text); }
  .fcount.loud-fault { color: var(--fault-text); }
  .flabel::first-letter { text-transform: uppercase; }
  .sortmenu { position: relative; min-width: 0; }
  .sort-chooser { max-width: 100%; padding-inline: 12px; border: 0; }
  svg { width: 16px; flex: none; stroke: currentColor; fill: none; stroke-width: 1.6; }
  .sortopts {
    position: absolute;
    z-index: 2;
    top: calc(100% + 4px);
    right: 0;
    display: grid;
    width: min(12rem, 65cqi);
    padding: 4px;
    border: 1px solid var(--border);
    border-radius: 12px;
    background: var(--paper);
    box-shadow: 0 8px 24px #0003;
  }
  .sortopts .ctl { justify-content: flex-start; }
  .sortopts .ctl[aria-pressed="false"] { background: transparent; border-color: transparent; }
  .partial-banner {
    margin: 8px var(--gutter);
    padding: 8px 12px;
    background: var(--wait-tint);
    border: 1px solid var(--wait-border);
    border-radius: 8px;
    color: var(--wait-text);
    font-size: .875rem;
  }
  .rows { flex: 1; min-height: 0; overflow-y: auto; overscroll-behavior: contain; }
  .rows > .empty-card { margin: 16px; }
  .parcel {
    position: relative;
    display: grid;
    grid-template-columns: minmax(0,1fr) fit-content(40%);
    grid-template-areas: "state age" "title title" "context eta";
    gap: 4px 12px;
    width: 100%;
    padding: 12px var(--gutter);
    text-align: left;
    background: transparent;
    border: 0;
    border-bottom: 1px solid var(--border);
    font-family: inherit;
    line-height: 1.4;
    cursor: pointer;
  }
  .parcel:hover, .fbtn:hover { background: var(--inset); }
  .parcel[aria-current="true"] { background: var(--selected); box-shadow: inset 4px 0 var(--accent); }
  .parcel:focus-visible { outline-offset: -3px; }
  .title { grid-area: title; font-size: 1.125rem; font-weight: 640; line-height: 1.3; color: var(--main); }
  .context { grid-area: context; display: flex; flex-wrap: wrap; gap: 0 8px; }
  .meta { grid-area: meta; }
  .stage::before { content: "·"; margin-right: 8px; }
  .stage { grid-area: stage; }
  .age { grid-area: age; text-align: right; }
  .eta { grid-area: eta; text-align: right; }
  .state { grid-area: state; display: flex; align-items: baseline; gap: 8px; font-weight: 600; }
  .state > span::first-letter { text-transform: uppercase; }
  .k-ask .state, .k-default .state { color: var(--wait-text); }
  .k-held .state { color: var(--fault-text); }
  .k-working .state { color: var(--run-text); }
  .k-parked .state { color: var(--accent); }
  .head, .dash, .track { display: none; }
  .track {
    grid-area: track;
    /* Gaps shrink past 20 stages so segments+gaps never exceed the 84px cap. */
    gap: min(3px, calc(60px / var(--n)));
    width: min(calc(var(--n) * 14px), 84px);
  }

  .seg {
    flex: 1 1 0;
    min-width: 0;
    height: 4px;
    border-radius: 2px;
    background: var(--dot-idle);
  }

  .seg.past { background: var(--dot-past); }
  .seg.now-run { background: var(--run); }
  .seg.now-wait { background: var(--wait); }
  .seg.now-fault { background: var(--fault); }
  .seg.now-idle { background: var(--dot-now-idle); }

  .sr {
    position: absolute;
    width: 1px;
    height: 1px;
    overflow: hidden;
    clip-path: inset(50%);
    white-space: nowrap;
  }

  @media (min-width: 821px) {
    .toolbar, .filters, .parcel, .head { --gutter: 24px; }
  }
  @container (max-width: 19rem) {
    .heading { flex-basis: 100%; }
    .tools { margin-left: 0; width: 100%; justify-content: space-between; }
    .sortopts { left: 0; right: auto; }
    .filters { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); }
    .fbtn { flex-direction: row-reverse; gap: 4px; }
  }
  @container (min-width: 29rem) {
    .filters { gap: 8px; }
    .fbtn { flex-direction: row-reverse; gap: 8px; }
    .fcount { font-size: .875rem; padding: 0 6px; background: var(--inset); border-radius: 6px; }
  }
  @container (min-width: 56rem) {
    .heading { display: flex; gap: 16px; align-items: baseline; }
    h1 { font-size: 1.75rem; }
    .fbtn { flex: none; padding-inline: 12px; }
    .head, .parcel {
      display: grid;
      grid-template-columns: minmax(0,1.3fr) minmax(0,2.5fr) minmax(0,1fr) 5rem 8rem;
      grid-template-areas: "state title stage age eta" "state meta track age eta";
      column-gap: 16px;
      align-items: center;
    }
    .head {
      position: sticky;
      top: 0;
      z-index: 1;
      grid-template-areas: "state parcel stage age eta";
      padding: 8px var(--gutter);
      background: var(--inset);
      border-bottom: 1px solid var(--border);
      color: var(--secondary);
      font: 600 .875rem/1.5 var(--sans);
    }
    .c-parcel { grid-area: parcel; }
    .c-status { grid-area: state; }
    .c-stage { grid-area: stage; }
    .c-age { grid-area: age; text-align: right; }
    .c-eta { grid-area: eta; text-align: right; }
    .parcel { scroll-margin-top: 3rem; padding-block: 16px; }
    .context { display: contents; }
    .stage::before { content: none; }
    .track { display: flex; align-self: start; }
    .label { display: none; }
    .dash { display: inline; }
  }
</style>
