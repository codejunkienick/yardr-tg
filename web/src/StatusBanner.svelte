<script lang="ts">
  import type { Translate } from "./api";
  import type { Issue } from "./state.svelte";

  let {
    issue,
    cached,
    tr,
    retry,
  }: { issue: Issue; cached: boolean; tr: Translate; retry: () => void } =
    $props();
</script>

<div class="banner" role="status">
  <span>{tr(issue === "expired" ? "mini.session_expired" : cached ? "mini.refresh_failed" : "mini.load_failed")}</span>
  {#if issue === "offline"}
    <button type="button" onclick={retry}>{tr("mini.retry")}</button>
  {/if}
</div>

<style>
  .banner {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    margin: 8px 12px 0;
    padding: 7px 11px;
    border: 1px solid var(--border);
    border-left: 2px solid var(--fault);
    border-radius: 8px;
    background: var(--surface);
    color: var(--text-2);
    font-size: 12px;
    flex-shrink: 0;
  }

  button {
    min-height: 40px;
    border: 1px solid var(--border);
    border-radius: 7px;
    background: var(--surface-2);
    color: var(--text);
    font: 600 12px var(--sans);
    padding: 6px 12px;
    cursor: pointer;
    flex-shrink: 0;
  }
</style>
