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

<div class="banner reader-notice" role="status">
  <span>{tr(issue === "expired" ? "mini.session_expired" : cached ? "mini.refresh_failed" : "mini.load_failed")}</span>
  {#if issue === "offline"}
    <button type="button" class="ctl" onclick={retry}>{tr("mini.retry")}</button>
  {/if}
</div>

<style>
  button {
    flex-shrink: 0;
  }
</style>
