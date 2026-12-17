<script lang="ts">
  import type { Translate } from "./api";
  import type { GapRow } from "./timeline";

  let { gap, open, tr, onclick }: { gap: GapRow; open: boolean; tr: Translate; onclick: () => void } = $props();
  const n = $derived(gap.rows.length);
  const range = $derived(tr("mini.timeline_range", { from: gap.rows[0].stop.stage, to: gap.rows[n - 1].stop.stage }));
</script>

<li class="gap">
  <div class="rail-col" aria-hidden="true"><div class="rail-line dotted"></div></div>
  <button type="button" class="gap-btn" aria-expanded={open} onclick={onclick}>
    <span class="gap-text">
      {open ? tr("mini.timeline_hide", { n }) : tr("mini.timeline_show", { n })}
      {#if !open}<span class="gap-range">{range}</span>{/if}
    </span>
    <span aria-hidden="true">{open ? "▾" : "▸"}</span>
  </button>
</li>

<style>
  .gap { display: grid; grid-template-columns: 18px minmax(0, 1fr); gap: 9px; }
  .rail-col { display: flex; justify-content: center; }
  .rail-line.dotted { border-left: 1.5px dotted var(--border-strong); width: 0; min-height: 44px; }
  .gap-btn {
    width: 100%;
    min-height: 44px;
    padding: 0 4px;
    border: 0;
    border-radius: 6px;
    background: transparent;
    color: var(--accent);
    font: inherit;
    font-size: 1rem;
    text-align: left;
    cursor: pointer;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
  }
  .gap-text { min-width: 0; overflow-wrap: anywhere; }
  .gap-range { font-family: var(--mono); font-size: .875rem; color: var(--muted); margin-left: 4px; }
</style>
