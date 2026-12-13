<script lang="ts">
  import type { Translate } from "./api";

  let { tr, onclose }: { tr: Translate; onclose: () => void } = $props();
  let el = $state<HTMLDialogElement>();

  $effect(() => {
    el?.showModal();
  });
</script>

<dialog bind:this={el} class="keyhelp surface" aria-labelledby="keyhelp-title" {onclose}>
  <h2 id="keyhelp-title">{tr("mini.keys_title")}</h2>
  <dl>
    <dt class="mono">↑ ↓ · J K</dt>
    <dd>{tr("mini.keys_move")}</dd>
    <dt class="mono">Enter</dt>
    <dd>{tr("mini.keys_open")}</dd>
    <dt class="mono">Esc</dt>
    <dd>{tr("mini.keys_back")}</dd>
  </dl>
  <button type="button" class="ctl" onclick={() => el?.close()}>{tr("mini.keys_close")}</button>
</dialog>

<style>
  .keyhelp {
    color: var(--text);
    padding: 16px;
    max-width: min(380px, calc(100% - 32px));
  }

  .keyhelp::backdrop {
    background: rgba(0, 0, 0, 0.5);
  }

  h2 {
    margin: 0 0 10px;
    font-size: 16px;
  }

  dl {
    display: grid;
    grid-template-columns: auto 1fr;
    gap: 8px 14px;
    margin: 0 0 14px;
    font-size: 14px;
  }

  dt, dd {
    margin: 0;
  }

  dd {
    color: var(--text-2);
  }
</style>
