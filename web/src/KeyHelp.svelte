<script lang="ts">
  import type { Translate } from "./api";

  let { tr, onclose }: { tr: Translate; onclose: () => void } = $props();
  let el = $state<HTMLDialogElement>();

  $effect(() => {
    const dialog = el;
    dialog?.showModal();
    return () => dialog?.close();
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
    padding: 24px;
    overflow-wrap: anywhere;
    max-width: min(380px, calc(100% - 32px));
  }

  .keyhelp::backdrop {
    background: rgba(0, 0, 0, 0.5);
  }

  h2 {
    margin: 0 0 10px;
    font-size: 1.25rem;
  }

  dl {
    display: grid;
    grid-template-columns: minmax(0, 6rem) minmax(0, 1fr);
    gap: 12px 16px;
    margin: 0 0 14px;
    font-size: 1rem;
  }

  dt, dd {
    margin: 0;
  }

  dd {
    color: var(--text-2);
  }
</style>
