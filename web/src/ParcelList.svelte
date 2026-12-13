<script lang="ts">
  import { onMount, tick } from "svelte";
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
    /** Phone layout; follows the 820 px breakpoint when omitted. */
    compact?: boolean;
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
    home, now, lang, filter, sort, error, fadeDuration, tr, compact,
    selectedID = $bindable(""), sortOpen = $bindable(false),
    focusID = "", scrollTop = 0, queueLabel = "", pending = false,
    selectFilter, selectSort, openDetail, onHelp, onFocusRestored, onScrollChange,
  }: Props = $props();
  const filters: Filter[] = ["in_transit", "moving", "your_turn", "held"];
  const sorts: SortMode[] = ["attention", "eta"];
  const narrow = window.matchMedia("(max-width: 820px)");
  let phone = $state(narrow.matches);
  const isCompact = $derived(compact ?? phone);
  const items = $derived(visibleParcels(home?.parcels, filter, sort));
  const blocking = $derived(home?.counts?.blocking_asks ?? 0);
  let listEl = $state<HTMLElement>();
  let sortBtn = $state<HTMLButtonElement>();
  let sortMenu = $state<HTMLElement>();
  let wasOpen = false;

  onMount(() => {
    const onChange = (e: MediaQueryListEvent) => { phone = e.matches; };
    narrow.addEventListener("change", onChange);
    void tick().then(() => {
      if (listEl && scrollTop > 0) listEl.scrollTop = scrollTop;
    });
    return () => {
      narrow.removeEventListener("change", onChange);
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

  function onEsc(e: KeyboardEvent) {
    if (e.key !== "Escape" || !sortOpen) return;
    e.preventDefault();
    e.stopPropagation();
    sortOpen = false;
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

<svelte:window onpointerdown={outside} onkeydown={onEsc} />

<section class="content wide list-region parcels" class:compact={isCompact} in:fade={{ duration: fadeDuration }}>
  <div class="toolbar">
    <fieldset class="filters" aria-label={tr("mini.filter_parcels")}>
      {#each filters as id (id)}
        {@const count = home?.counts?.[id] ?? 0}
        <button type="button" class="fbtn" aria-pressed={filter === id} onclick={() => pickFilter(id)}>
          <span class="fcount" class:loud-wait={id === "your_turn" && blocking > 0} class:loud-fault={id === "held" && count > 0}>{count}</span>
          <span class="flabel">{tr(`mini.chip.${id}`)}</span>
        </button>
      {/each}
    </fieldset>
    <div class="sortmenu" bind:this={sortMenu}>
      {#if queueLabel}<span class="snapshot">{queueLabel}</span>{/if}
      {#if isCompact}
        <button type="button" class="ctl sort-chooser" bind:this={sortBtn} aria-haspopup="true" aria-expanded={sortOpen} onclick={() => { sortOpen = !sortOpen; }}>
          <span class="muted">{tr("mini.sort_by")}</span> {tr(`mini.sort_${sort}`)} <span aria-hidden="true">{sortOpen ? "▴" : "▾"}</span>
        </button>
      {:else}
        <span class="muted" id="sort-label">{tr("mini.sort_by")}</span>
      {/if}
      {#if !isCompact || sortOpen}
        <fieldset class={["sortopts", isCompact && "pop"]} aria-label={tr("mini.sort_by")}>
          {#each sorts as id (id)}
            <button type="button" class="ctl" aria-pressed={sort === id} onclick={() => pickSort(id)}>{tr(`mini.sort_${id}`)}</button>
          {/each}
        </fieldset>
      {/if}
    </div>
  </div>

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
      {#if !isCompact}
        <div class="head" aria-hidden="true">
          <span class="c-parcel">{tr("mini.col_parcel")}</span>
          <span class="c-stage">{tr("mini.col_stage")}</span>
          <span class="c-status">{tr("mini.col_status")}</span>
          <span class="c-age">{tr("mini.col_age")}</span>
          <span class="c-eta">{tr("mini.col_eta")}</span>
        </div>
      {/if}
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
          <span class="title">{parcel.title || parcel.id}</span>
          <span class="meta mono">
            <span class="ident">{[parcel.id, depot].filter(Boolean).join(" · ")}</span>
            <span class="stage">{parcel.stage}</span>
            {#if age}<span class="age">{age}</span>{/if}
          </span>
          <span class="track" style:--n={d.total} aria-hidden="true">
            {#each { length: d.total } as _, index (index)}
              <i class={["seg", index < d.current ? "past" : index === d.current ? `now-${parcel.state || "idle"}` : ""]}></i>
            {/each}
          </span>
          <span class="sr">{tr("mini.stage_of", { n: d.current + 1, total: d.total })}</span>
          <span class="state"><StatusDot tone={parcel.state} /><span class="reason">{st.reason}</span></span>
          <span class="eta mono">
            {#if parcel.expected}{isCompact ? tr("mini.eta", { value: parcel.expected }) : parcel.expected}{:else if !isCompact}<span aria-hidden="true">—</span>{/if}
          </span>
        </button>
      {/each}
    {/if}
  </section>
</section>

<style>
  .parcels {
    overflow: hidden;
    padding: 0 var(--sa-r) 0 var(--sa-l);
    gap: 0;
  }

  .toolbar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 8px 12px;
    padding: 8px 12px;
    border-bottom: 1px solid var(--border-dim);
    flex-shrink: 0;
  }

  .compact .toolbar {
    padding: 0;
    gap: 0;
  }

  fieldset {
    margin: 0;
    padding: 0;
    border: 0;
    min-width: 0;
  }

  .filters {
    display: flex;
    gap: 6px;
  }

  .compact .filters {
    display: grid;
    grid-template-columns: repeat(4, minmax(0, 1fr));
    gap: 0;
    width: 100%;
    border-bottom: 1px solid var(--border-dim);
  }

  .fbtn {
    display: inline-flex;
    align-items: baseline;
    gap: 7px;
    min-height: 44px;
    padding: 8px 12px;
    border: 1px solid transparent;
    border-radius: 8px;
    background: transparent;
    color: var(--text-2);
    font: 600 13px var(--sans);
    cursor: pointer;
  }

  .fbtn:active { background: var(--surface-press); }

  .fbtn[aria-pressed="true"] {
    background: var(--selected);
    color: var(--text);
    border-color: var(--accent);
  }

  .compact .fbtn {
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 1px;
    min-height: 52px;
    padding: 6px 2px;
    border-radius: 0;
    border-width: 0 0 2px;
    min-width: 0;
  }

  .compact .fbtn[aria-pressed="true"] { border-color: transparent transparent var(--accent); }

  .fcount {
    font: 700 16px var(--mono);
    font-variant-numeric: tabular-nums;
    color: var(--text);
  }

  .fcount.loud-wait { color: var(--wait-text); }
  .fcount.loud-fault { color: var(--fault-text); }

  .flabel {
    min-width: 0;
    max-width: 100%;
    font-size: 12.5px;
    line-height: 1.2;
    text-align: center;
    overflow-wrap: anywhere;
  }

  .sortmenu {
    position: relative;
    display: flex;
    align-items: center;
    gap: 8px;
  }

  .compact .sortmenu {
    width: 100%;
    justify-content: flex-end;
    padding: 0 12px;
    border-bottom: 1px solid var(--border-dim);
  }

  .muted { color: var(--text-2); font-size: 13px; }

  .snapshot {
    margin-right: auto;
    min-width: 0;
    color: var(--text-2);
    font-size: 12.5px;
    font-variant-numeric: tabular-nums;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .sortopts {
    display: flex;
    gap: 4px;
  }

  .sortopts.pop {
    position: absolute;
    z-index: 5;
    top: 100%;
    right: 12px;
    flex-direction: column;
    gap: 0;
    min-width: 160px;
    padding: 4px;
    border: 1px solid var(--border-strong);
    border-radius: 10px;
    background: var(--surface-2);
    box-shadow: 0 8px 24px rgba(0, 0, 0, 0.35);
  }

  .pop .ctl {
    justify-content: flex-start;
    border-color: transparent;
    background: transparent;
  }

  .pop .ctl[aria-pressed="true"] { background: var(--selected); }
  .sort-chooser { border-color: transparent; background: transparent; }

  .partial-banner {
    margin: 8px 12px 0;
    padding: 8px 11px;
    border-radius: 9px;
    background: rgba(211, 96, 47, 0.12);
    border: 1px solid rgba(211, 96, 47, 0.4);
    color: var(--wait-text);
    font-size: 13px;
    line-height: 1.35;
  }

  .rows {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
  }

  .rows > .empty-card { margin: 12px; }

  .parcel {
    display: grid;
    grid-template-columns: minmax(0, 1fr) auto;
    grid-template-areas: "title title" "meta track" "state eta";
    align-items: center;
    gap: 4px 12px;
    width: 100%;
    padding: 10px 12px;
    text-align: left;
    background: transparent;
    border: 0;
    border-bottom: 1px solid var(--border-dim);
    border-radius: 0;
    color: inherit;
    font: inherit;
    cursor: pointer;
    position: relative;
  }

  .parcel:active { background: var(--surface-press); }
  .parcel:focus-visible { outline-offset: -2px; }
  .parcel.k-ask { box-shadow: inset 3px 0 0 var(--wait); }
  .parcel.k-held { box-shadow: inset 3px 0 0 var(--fault); }
  .parcel[aria-current="true"] {
    border-bottom-color: var(--border-dim);
    box-shadow: inset 3px 0 0 var(--accent);
  }

  .title {
    grid-area: title;
    font-size: 15px;
    font-weight: 600;
    line-height: 1.3;
    color: var(--text);
    overflow-wrap: anywhere;
  }

  .meta {
    grid-area: meta;
    display: flex;
    flex-wrap: wrap;
    min-width: 0;
    color: var(--text-2);
    overflow-wrap: anywhere;
  }

  .meta > * + *::before {
    content: "·";
    margin-inline: 5px;
  }

  .track {
    grid-area: track;
    display: flex;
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

  .state {
    grid-area: state;
    display: flex;
    align-items: flex-start;
    gap: 6px;
    min-width: 0;
    font-size: 13px;
    font-weight: 600;
    color: var(--text-2);
  }

  .reason { min-width: 0; overflow-wrap: anywhere; }
  .k-ask .state { color: var(--wait-text); font-weight: 700; }
  .k-held .state { color: var(--fault-text); }
  .k-working .state { color: color-mix(in srgb, var(--run-text) 60%, var(--text)); }
  .k-default .state { font-weight: 500; }
  .k-parked .state, .k-idle .state { font-weight: 500; }

  .eta {
    grid-area: eta;
    justify-self: end;
    color: var(--text-2);
    white-space: nowrap;
  }

  .age { white-space: nowrap; }

  .sr {
    position: absolute;
    width: 1px;
    height: 1px;
    overflow: hidden;
    clip-path: inset(50%);
    white-space: nowrap;
  }

  .head { display: none; }

  @media (min-width: 821px) {
    .parcels.wide:not(.compact) {
      padding-inline: max(24px, var(--sa-l)) max(24px, var(--sa-r));
    }

    .parcels:not(.compact) .rows {
      margin: 0 0 12px;
      border: 1px solid var(--border);
      border-radius: 12px;
      background: var(--surface);
    }

    .parcels:not(.compact) .toolbar { border-bottom: 0; padding: 16px 0 12px; }

    .parcels:not(.compact) .head,
    .parcels:not(.compact) .parcel {
      display: grid;
      /* ETA fits a 13-char range (98px measured) without scrollport overflow. */
      grid-template-columns: minmax(0, 1fr) 150px minmax(0, 220px) 64px 112px;
      grid-template-areas:
        "title stage state age eta"
        "meta track state age eta";
      column-gap: 16px;
    }

    .parcels:not(.compact) .head {
      position: sticky;
      top: 0;
      z-index: 1;
      grid-template-areas: "parcel stage state age eta";
      padding: 10px 12px;
      background: var(--surface);
      border-bottom: 1px solid var(--border);
      color: var(--text-2);
      font: 700 11px var(--sans);
      letter-spacing: 0.06em;
      text-transform: uppercase;
    }

    .c-parcel { grid-area: parcel; }
    .c-stage { grid-area: stage; }
    .c-status { grid-area: state; }
    .c-age { grid-area: age; }
    .c-eta { grid-area: eta; }

    /* Matches the 34px sticky column header so keyboard focus never hides a title. */
    .parcels:not(.compact) .parcel { scroll-margin-top: 34px; }

    .parcels:not(.compact) .meta { display: contents; }
    .parcels:not(.compact) .meta > * + *::before { content: none; }
    .parcels:not(.compact) .ident { grid-area: meta; }
    .parcels:not(.compact) .stage { grid-area: stage; align-self: end; font: 600 13px var(--sans); color: var(--text); }
    .parcels:not(.compact) .age { grid-area: age; align-self: center; }
    .parcels:not(.compact) .track { justify-self: start; align-self: start; }
    .parcels:not(.compact) .state { align-self: center; }
    .parcels:not(.compact) .eta { justify-self: start; align-self: center; }
  }
</style>
