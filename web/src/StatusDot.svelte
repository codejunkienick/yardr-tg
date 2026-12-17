<script lang="ts">
  import type { ParcelKind, Translate } from "./api";

  // Glyph shape and words carry the state; colour only reinforces it.
  let { tone, tr, reason }: { tone?: string; tr?: Translate; reason?: ParcelKind } = $props();
  const kind = $derived(
    tone === "run" || tone === "wait" || tone === "fault" || tone === "closed" ? tone : "idle",
  );
  const glyphs = { run: "▶", wait: "◆", fault: "■", idle: "○", closed: "●" };
  const reasons = { ask: "?", held: "Ⅱ", working: "▸", parked: "→", default: "◷", idle: "·" };
  const keys = {
    run: "mini.status_running",
    wait: "mini.needs_answer",
    fault: "mini.status_held",
    idle: "mini.status_idle",
    closed: "mini.status_closed",
  };
  const word = $derived(tr?.(keys[kind]) ?? "");
</script>

{#if reason}
  <i class="reason" aria-hidden="true">{reasons[reason]}</i>
{:else}
  <span class={["dot", kind]} role={word ? undefined : "presentation"}>
    <i aria-hidden="true">{glyphs[kind]}</i>
    {#if word}<span class="word">{word}</span>{/if}
  </span>
{/if}

<style>
  .reason {
    display: inline-grid;
    place-items: center;
    font: 700 .8125rem/1 var(--sans);
    width: 1.125rem;
    height: 1.125rem;
    border: 1.5px solid currentColor;
    border-radius: 50%;
    flex: none;
  }
  .dot {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    flex-shrink: 0;
    color: var(--idle-text);
    font: 600 .875rem var(--sans);
  }

  .dot i {
    font-style: normal;
    font-size: .8125rem;
    line-height: 1;
  }

  .dot.run { color: var(--run-text); }
  .dot.wait { color: var(--wait-text); }
  .dot.fault { color: var(--fault-text); }
</style>
