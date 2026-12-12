<script lang="ts">
  import type { Move, Translate } from "./api";

  let { moves, canRelease, busy, submit, tr }: {
    moves: Move[];
    canRelease: boolean;
    busy: boolean;
    submit: (move?: Move, note?: string) => void;
    tr: Translate;
  } = $props();

  let picking = $state(false);
  let selected = $state<Move>();
  let note = $state("");

  // A refresh that changes the offered moves invalidates any open picker.
  const movesKey = $derived(moves.map((m) => `${m.kind}:${m.outcome ?? ""}:${m.to}`).join("|"));
  $effect(() => {
    movesKey;
    picking = false;
    selected = undefined;
    note = "";
  });

  function choose(move: Move) {
    if (move.note_required) {
      selected = move;
      note = "";
    } else {
      submit(move);
    }
  }

  function toggleMoves() {
    if (moves.length === 1 && !moves[0].note_required) {
      choose(moves[0]);
      return;
    }
    picking = !picking;
    selected = picking && moves.length === 1 ? moves[0] : undefined;
    note = "";
  }
</script>

<div class="actions">
  {#if moves.length}
    <button type="button" disabled={busy} aria-expanded={moves.length > 1 || moves[0].note_required ? picking : undefined}
      onclick={toggleMoves}>{tr("mini.move_tag")}{moves.length > 1 ? " ▾" : ""}</button>
  {/if}
  {#if canRelease}
    <button type="button" disabled={busy} onclick={() => submit()}>{tr("mini.release")}</button>
  {/if}
</div>

{#if picking && !selected}
  <div class="picker">
    {#each moves as move (`${move.kind}:${move.outcome ?? move.to}`)}
      <button type="button" disabled={busy} onclick={() => choose(move)}>{move.label}</button>
    {/each}
  </div>
{:else if picking && selected}
  {@const move = selected}
  <form class="picker" onsubmit={(event) => {
    event.preventDefault();
    if (note.trim() && !busy) submit(move, note.trim());
  }}>
    <label>
      {tr("mini.move_note")}
      <textarea rows="2" maxlength="600" required disabled={busy} bind:value={note}></textarea>
    </label>
    <div class="actions">
      <button type="button" disabled={busy} onclick={() => {
        selected = undefined;
        picking = moves.length > 1;
      }}>{tr("mini.cancel_action")}</button>
      <button type="submit" disabled={busy || !note.trim()}>{move.label}</button>
    </div>
  </form>
{/if}

<style>
  .actions { display: flex; flex-wrap: wrap; gap: 8px; }

  .picker {
    display: grid;
    gap: 8px;
    padding: 10px;
    border: 1px solid var(--border);
    border-radius: 8px;
    background: var(--surface);
  }

  button, textarea {
    min-height: 40px;
    padding: 7px 10px;
    border: 1px solid var(--border);
    border-radius: 8px;
    background: var(--surface-2);
    color: var(--text);
    font: 550 13px var(--sans);
  }

  button { cursor: pointer; }
  button:disabled { opacity: 0.6; cursor: default; }
  label { display: grid; gap: 6px; color: var(--text-2); font-size: 12px; }
  textarea { width: 100%; resize: vertical; }
</style>
