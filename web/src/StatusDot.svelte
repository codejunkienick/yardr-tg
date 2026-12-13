<script lang="ts">
  import type { Translate } from "./api";

  // Glyph shape and words carry the state; colour only reinforces it.
  let { tone, tr }: { tone?: string; tr?: Translate } = $props();
  const kind = $derived(
    tone === "run" || tone === "wait" || tone === "fault" || tone === "closed" ? tone : "idle",
  );
  const glyphs = { run: "▶", wait: "◆", fault: "■", idle: "○", closed: "●" };
  const keys = {
    run: "mini.status_running",
    wait: "mini.needs_answer",
    fault: "mini.status_held",
    idle: "mini.status_idle",
    closed: "mini.status_closed",
  };
  const word = $derived(tr?.(keys[kind]) ?? "");
</script>

<span class={["dot", kind]} role={word ? undefined : "presentation"}
  ><i aria-hidden="true">{glyphs[kind]}</i>{#if word}<span class="word">{word}</span>{/if}</span
>

<style>
  .dot {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    flex-shrink: 0;
    color: var(--idle-text);
    font: 600 12px var(--sans);
  }

  .dot i {
    font-style: normal;
    font-size: 11px;
    line-height: 1;
  }

  .dot.run { color: var(--run-text); }
  .dot.wait { color: var(--wait-text); }
  .dot.fault { color: var(--fault-text); }
</style>
