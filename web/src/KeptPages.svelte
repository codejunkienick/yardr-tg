<script lang="ts">
  import type { KeptPage, Translate } from "./api";

  let { pages, tr }: { pages?: KeptPage[]; tr: Translate } = $props();
</script>

{#each pages ?? [] as page}
  {#if page.page_kind === "deck" || page.page_kind === "board"}
    <div class="kept-page">
      <strong>{tr(`mini.page_${page.page_kind}`)}</strong>{#if page.name}{" · "}<bdi>{page.name}</bdi>{/if}
    </div>
  {/if}
{/each}

<style>
  .kept-page { overflow-wrap: anywhere; color: var(--text-2); font-size: .9375rem; }
  strong { color: var(--main); }
</style>
