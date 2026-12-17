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
    <button type="button" class="ctl" onclick={retry}>{tr("mini.retry")}</button>
  {/if}
</div>

<style>
  .banner {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    flex-wrap: wrap;
    margin: 8px 16px 0;
    padding: 8px 12px;
    border: 1px solid var(--border);
    border-left: 3px solid var(--fault);
    border-radius: 8px;
    background: var(--surface);
    color: var(--text-2);
    font-size: 1rem;
    flex-shrink: 0;
  }

  button {
    flex-shrink: 0;
  }
</style>
