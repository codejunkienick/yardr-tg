<script lang="ts">
  import { fade } from "svelte/transition";
  import { formatDuration, type Home, type LineBadge, type Translate } from "./api";
  import StatusDot from "./StatusDot.svelte";

  interface Props {
    home?: Home;
    error: boolean;
    fadeDuration: number;
    hidden: boolean;
    tr: Translate;
    openDetail: (id: string) => void;
  }

  let { home, error, fadeDuration, hidden, tr, openDetail }: Props = $props();
  let expanded = $state<Record<string, boolean>>({});
  const lines = $derived(home?.lines ?? []);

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
    const seconds = Math.floor((Date.now() - Date.parse(at)) / 1000);
    return formatDuration(seconds);
  }

  function shortBeadID(id: string, depot: string): string {
    const prefix = `${depot}-`;
    return depot !== "" && id.startsWith(prefix) ? id.slice(prefix.length) : id;
  }
</script>

{#snippet beadRow(id: string, title: string, state = "", age = "", depot = "")}
  <button type="button" class="bead-row" onclick={() => openDetail(id)}>
    {#if state}<StatusDot tone={state === "wait" ? "wait" : state === "fault" ? "fault" : "idle"} />{/if}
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

<main class="content" {hidden} in:fade={{ duration: fadeDuration }}>
  {#if error || !home || !lines.length}
    <div class="empty-card" role="status">{tr(error ? "mini.unavailable" : !home ? "mini.loading" : "mini.lines_empty")}</div>
  {:else}
    {#each lines as line (line.depot)}
      <section class="depot">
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

        {#each line.stages ?? [] as stage (stage.stage)}
          <div class="stage" class:manual={stage.human}>
            <div class="stage-head">
              <span class="stage-name">{stage.stage}</span>
              <span class="stage-open">{stage.open}</span>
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
          <div class="landed-head">{tr("mini.lines_landed_24h")}</div>
          {#each line.landings as landing (landing.bead)}
            {@render beadRow(landing.bead, landing.title, "", landedAge(landing.landed_at), line.depot)}
          {/each}
        {/if}
      </section>
    {/each}
  {/if}
</main>

<style>
  .content[hidden] { display: none; }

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
    color: #F4B39A;
    border-color: rgba(211, 96, 47, 0.55);
    background: rgba(211, 96, 47, 0.14);
  }

  .badge-fault {
    color: #F6B8B1;
    border-color: rgba(229, 103, 90, 0.55);
    background: rgba(229, 103, 90, 0.14);
  }

  .stage {
    border-left: 2px solid #3D4248;
    padding-left: 9px;
    display: flex;
    flex-direction: column;
    gap: 5px;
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
  }

  .stage-open {
    font-family: var(--mono);
    font-size: 11px;
    color: var(--muted);
  }

  .bead-row {
    width: 100%;
    display: flex;
    align-items: center;
    gap: 7px;
    text-align: left;
    background: #191C1E;
    border: 1px solid var(--border-dim);
    border-radius: 8px;
    padding: 7px 9px;
    color: inherit;
    font: inherit;
    cursor: pointer;
  }

  .bead-row:active { background: #212427; }

  .bead-id {
    font-family: var(--mono);
    font-size: 11px;
    color: var(--muted);
    white-space: nowrap;
    flex-shrink: 0;
  }

  .bead-title {
    font-size: 12.5px;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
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
    font-family: var(--mono);
    font-size: 12px;
    color: var(--text-2);
    background: #202326;
    border: 1px dashed #383D43;
    border-radius: 8px;
    padding: 7px 9px;
    cursor: pointer;
  }

  .landed-head {
    font-family: var(--mono);
    font-size: 11px;
    color: var(--muted);
    margin-top: 2px;
  }
</style>
