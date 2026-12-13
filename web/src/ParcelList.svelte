<script lang="ts">
  import { fade } from "svelte/transition";
  import { defaultCountdown, type Filter, formatDuration, type Home, type Parcel, type SortMode, type Translate } from "./api";
  import { listKeys } from "./listKeys";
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
    selectFilter: (filter: Filter) => void;
    selectSort: (sort: SortMode) => void;
    openDetail: (id: string) => void;
    onHelp: () => void;
  }

  let { home, now, lang, filter, sort, error, fadeDuration, tr, selectFilter, selectSort, openDetail, onHelp }: Props = $props();
  const filters: Filter[] = ["in_transit", "moving", "your_turn", "held"];
  const sorts: SortMode[] = ["attention", "eta"];
  const items = $derived.by(() => {
    const list = (home?.parcels ?? []).filter((parcel) => parcel.filters?.[filter]);
    if (sort !== "eta") return list;
    return [...list].sort(
      (a, b) => (a.eta_rank ?? Number.MAX_SAFE_INTEGER) - (b.eta_rank ?? Number.MAX_SAFE_INTEGER),
    );
  });
  const blocking = $derived(home?.counts?.blocking_asks ?? 0);

  function status(parcel: Parcel, now: number, lang: string) {
    const age = parcel.since
      ? formatDuration(Math.floor((now - Date.parse(parcel.since)) / 1000), tr)
      : "";
    let parts: (string | undefined)[];
    let tone = "";
    let tag = parcel.expected ? tr("mini.eta", { value: parcel.expected }) : "";
    if (parcel.open_ask) {
      const askText = parcel.ask_number
        ? parcel.ask_count && parcel.ask_count > 1
          ? tr("mini.ask_label_more", { n: parcel.ask_number, more: parcel.ask_count - 1 })
          : tr("mini.ask_label", { n: parcel.ask_number })
        : "";
      parts = [parcel.stage, askText];
      tone = "wait";
      tag = tr("mini.needs_answer");
    } else if (parcel.default_at) {
      parts = [parcel.stage, defaultCountdown(parcel.default_at, now, lang)];
      tag = tr("mini.will_default");
    } else if (parcel.held) {
      const reason = parcel.remark;
      parts = [!reason ? tr("mini.status_held") : reason.toLowerCase().startsWith("held") ? reason : tr("mini.held_prefix", { reason })];
      tone = "fault";
      tag = tr("mini.status_held");
    } else if (parcel.working) {
      parts = [parcel.stage, parcel.model];
    } else if (parcel.parked_move) {
      parts = [parcel.stage, tr("mini.ready_to_move")];
      tag = tr("mini.move_tag");
    } else {
      parts = [parcel.stage, parcel.remark || tr("mini.waiting")];
    }
    return { label: [...parts, age].filter(Boolean).join(" · "), tone, tag };
  }
</script>

<div class="chips" role="tablist" aria-label={tr("mini.parcels")}>
  {#each filters as id (id)}
    {@const count = home?.counts?.[id] ?? 0}
    <button type="button" class="chip" role="tab" aria-selected={filter === id} onclick={() => selectFilter(id)}>
      {tr(`mini.chip.${id}`)}
      <span class="chip-count" class:loud-wait={id === "your_turn" && blocking > 0} class:loud-fault={id === "held" && count > 0}>{count}</span>
    </button>
  {/each}
</div>

<div class="sortbar">
  {#each sorts as id (id)}
    <button type="button" class="sort-btn" class:active={sort === id} aria-pressed={sort === id} onclick={() => selectSort(id)}>
      {tr(`mini.sort_${id}`)}
    </button>
  {/each}
</div>

<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<main class="content list-region" in:fade={{ duration: fadeDuration }} onkeydown={(e) => listKeys(e, onHelp)}>
  {#if home?.moves_unavailable}
    <div class="partial-banner" role="status">{tr("mini.moves_unavailable")}</div>
  {/if}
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
    {#each items as parcel (parcel.id)}
      {@const st = status(parcel, now, lang)}
      {@const current = parcel.stage_dots?.current ?? 0}
      <button type="button" class="parcel" data-row class:attention-wait={parcel.state === "wait" || parcel.open_ask} class:attention-fault={parcel.state === "fault"} onclick={() => openDetail(parcel.id)}>
        <span class="parcel-top">
          <span class="parcel-id"><StatusDot tone={parcel.state} {tr} />{[parcel.id, parcel.depot].filter(Boolean).join(" · ")}</span>
          <span class="stage-bar" aria-hidden="true">
            {#each { length: Math.max(1, parcel.stage_dots?.total || 1) } as _, index (index)}
              <i class={["sdot", index < current ? "past" : index === current ? `now-${parcel.state || "idle"}` : ""]}></i>
            {/each}
          </span>
        </span>
        <span class="parcel-title">{parcel.title || parcel.id}</span>
        <span class="parcel-status">
          <span class="parcel-status-left" class:wait-txt={st.tone === "wait"} class:fault-txt={st.tone === "fault"}>{st.label}</span>
          {#if st.tag}<span class={parcel.open_ask ? "urgent-pill" : parcel.default_at || (parcel.parked_move && !parcel.working && !st.tone) ? "quiet-tag" : "eta-pill"}>{st.tag}</span>{/if}
        </span>
      </button>
    {/each}
  {/if}
</main>

<style>
  .chips {
    display: flex;
    gap: 6px;
    padding: 9px 14px;
    border-bottom: 1px solid var(--border-dim);
    overflow-x: auto;
    flex-shrink: 0;
    scrollbar-width: none;
  }

  .chips::-webkit-scrollbar { display: none; }

  .chip {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    min-height: 44px;
    padding: 8px 12px;
    border-radius: 999px;
    font: 500 13px var(--sans);
    background: var(--surface);
    color: var(--text-2);
    border: 1px solid var(--border);
    white-space: nowrap;
    cursor: pointer;
  }

  .chip[aria-selected="true"] {
    background: var(--selected);
    color: var(--text);
    border-color: var(--accent);
  }

  .chip-count {
    font-family: var(--mono);
    font-size: 12px;
    font-variant-numeric: tabular-nums;
    color: var(--text-2);
  }

  .chip-count.loud-wait {
    color: var(--wait);
    font-weight: 700;
  }

  .chip-count.loud-fault {
    color: var(--fault);
    font-weight: 700;
  }

  .sortbar {
    display: flex;
    gap: 6px;
    padding: 7px 14px;
    border-bottom: 1px solid var(--border-dim);
    flex-shrink: 0;
  }

  .sort-btn {
    flex: 1;
    min-height: 44px;
    border: 1px solid var(--border);
    border-radius: 8px;
    background: var(--surface);
    color: var(--text-2);
    font: 500 13px var(--sans);
    padding: 8px 10px;
    white-space: nowrap;
    cursor: pointer;
  }

  .sort-btn.active {
    background: var(--selected);
    color: var(--text);
    border-color: var(--accent);
  }

  .parcel {
    width: 100%;
    text-align: left;
    background: var(--surface);
    border: 1px solid var(--border-dim);
    border-radius: 11px;
    padding: 10px 12px;
    display: flex;
    flex-direction: column;
    gap: 6px;
    color: inherit;
    font: inherit;
    cursor: pointer;
  }

  .parcel:active { background: var(--surface-press); }
  .parcel.attention-wait { border-left: 2px solid var(--wait); }
  .parcel.attention-fault { border-left: 2px solid var(--fault); }

  .parcel-top {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
  }

  .parcel-id {
    font-family: var(--mono);
    font-size: 12.5px;
    font-variant-numeric: tabular-nums;
    color: var(--text-2);
    display: inline-flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .stage-bar {
    display: inline-flex;
    align-items: center;
    gap: 3px;
    flex-shrink: 0;
  }

  .sdot {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: var(--dot-idle);
  }

  .sdot.past { background: var(--dot-past); }
  .sdot.now-run { background: var(--run); width: 7px; height: 7px; }
  .sdot.now-wait { background: var(--wait); width: 7px; height: 7px; }
  .sdot.now-fault { background: var(--fault); width: 7px; height: 7px; }
  .sdot.now-idle { background: var(--dot-now-idle); width: 7px; height: 7px; }

  .parcel-title {
    font-size: 15px;
    font-weight: 560;
    line-height: 1.3;
    color: var(--text);
    overflow-wrap: anywhere;
  }

  .parcel-status {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    font-size: 12.5px;
    font-variant-numeric: tabular-nums;
    color: var(--text-2);
    font-family: var(--mono);
  }

  .parcel-status-left {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .wait-txt { color: var(--wait-text); }
  .fault-txt { color: var(--fault-text); }

  .partial-banner {
    padding: 8px 11px;
    border-radius: 9px;
    background: rgba(211, 96, 47, 0.12);
    border: 1px solid rgba(211, 96, 47, 0.4);
    color: var(--wait-text);
    font-size: 13px;
    line-height: 1.35;
  }

  .urgent-pill {
    font-family: var(--mono);
    font-size: 12px;
    font-weight: 700;
    color: var(--wait-text);
    background: rgba(211, 96, 47, 0.18);
    border: 1px solid rgba(211, 96, 47, 0.55);
    padding: 1px 6px;
    border-radius: 5px;
    white-space: nowrap;
    flex-shrink: 0;
  }

  .quiet-tag {
    font-family: var(--mono);
    font-size: 12px;
    color: var(--text-2);
    background: var(--surface-2);
    border: 1px dashed var(--border-strong);
    padding: 1px 6px;
    border-radius: 5px;
    white-space: nowrap;
    flex-shrink: 0;
  }

  @media (min-width: 821px) {
    .chips, .sortbar {
      padding-left: max(calc(14px + var(--sa-l)), calc((100% - 880px) / 2 + 14px + var(--sa-l)));
      padding-right: max(calc(14px + var(--sa-r)), calc((100% - 880px) / 2 + 14px + var(--sa-r)));
    }
  }
</style>
