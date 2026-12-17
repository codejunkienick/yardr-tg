<script lang="ts">
  import type { Move, Translate } from "./api";

  let {
    stage = "",
    revision,
    hold = false,
    moves,
    canRelease,
    busy,
    submit,
    toggleHold,
    cancelBead,
    onNote,
    noteOpen = false,
    tr,
  }: {
    stage?: string;
    revision: string;
    hold?: boolean;
    moves: Move[];
    canRelease: boolean;
    busy: boolean;
    submit: (move?: Move, note?: string, revision?: string) => void;
    toggleHold: (hold: boolean, revision?: string) => void;
    cancelBead: (reason: string, revision?: string) => void;
    onNote?: () => void;
    noteOpen?: boolean;
    tr: Translate;
  } = $props();

  let picking = $state(false);
  let selected = $state<Move>();
  let moreOpen = $state(false);
  let confirmingRelease = $state(false);
  let confirmingCancel = $state(false);
  let note = $state("");
  let cancelReason = $state("");

  // A refresh that changes the revision or offered actions invalidates any open review panel.
  const stateKey = $derived(
    `${revision}|${hold ? 1 : 0}|${canRelease ? 1 : 0}|${moves.map((m) => `${m.kind}:${m.outcome ?? ""}:${m.to}:${m.note_required ? 1 : 0}:${m.terminal ? 1 : 0}:${m.label}`).join("|")}`,
  );
  $effect(() => {
    stateKey;
    picking = false;
    selected = undefined;
    moreOpen = false;
    confirmingRelease = false;
    confirmingCancel = false;
    note = "";
    cancelReason = "";
  });

  const shortRev = $derived(revision.slice(0, 6));

  function toggleMoves() {
    moreOpen = false;
    confirmingRelease = false;
    confirmingCancel = false;
    cancelReason = "";
    picking = !picking;
    selected = picking && moves.length === 1 ? moves[0] : undefined;
    note = "";
  }

  function choose(move: Move) {
    selected = move;
    note = "";
  }

  function toggleMore() {
    picking = false;
    selected = undefined;
    note = "";
    if (moreOpen) {
      moreOpen = false;
      confirmingRelease = false;
      confirmingCancel = false;
      cancelReason = "";
    } else {
      moreOpen = true;
    }
  }

  function cancelMove() {
    selected = undefined;
    note = "";
    picking = moves.length > 1;
  }

  function cancelRelease() {
    confirmingRelease = false;
    moreOpen = false;
  }

  function cancelCancelPanel() {
    confirmingCancel = false;
    cancelReason = "";
    moreOpen = false;
  }
</script>

<div class="actions">
  {#if moves.length}
    <button type="button" disabled={busy} aria-expanded={picking}
      onclick={toggleMoves}>{tr("mini.move_tag")}{moves.length > 1 ? " ▾" : ""}</button>
  {/if}
  {#if onNote}
    <button type="button" class="secondary-btn" disabled={busy} aria-expanded={noteOpen}
      onclick={onNote}>{tr("mini.note_btn")}</button>
  {/if}
  <button type="button" class="secondary-btn" class:hold-active={hold} disabled={busy}
    onclick={() => toggleHold(!hold, revision)}>{tr(hold ? "mini.unhold" : "mini.hold")}</button>
  <button type="button" class="secondary-btn" disabled={busy} aria-expanded={moreOpen}
    onclick={toggleMore}>{tr("mini.more_actions")} ▾</button>
</div>

{#if picking && !selected}
  <div class="picker">
    {#each moves as move (`${move.kind}:${move.outcome ?? move.to}`)}
      <button type="button" disabled={busy} onclick={() => choose(move)}>
        <span>{move.label}</span>
        <small class="dest-tag">{stage ? `${stage} → ${move.to}` : move.to}</small>
      </button>
    {/each}
  </div>
{:else if picking && selected}
  {@const move = selected}
  {@const needsNote = !!move.note_required}
  <form class="picker review-panel" class:terminal-panel={move.terminal} onsubmit={(event) => {
    event.preventDefault();
    if (busy || (needsNote && !note.trim())) return;
    submit(move, needsNote ? note.trim() : "", revision);
  }}>
    <div class="review-head">
      <strong>{move.label}</strong>
      <span class="rev-pill">{tr("mini.revision", { value: shortRev })}</span>
    </div>
    <div class="review-dest">{tr("mini.move_destination", { from: stage || "—", to: move.to })}</div>
    <p class="review-warn" class:terminal-warn={move.terminal}>
      {tr(move.terminal ? "mini.move_terminal_warn" : "mini.move_effect_note", { to: move.to })}
    </p>
    {#if needsNote}
      <label>
        {tr("mini.move_note")}
        <textarea rows="2" maxlength="600" required disabled={busy} bind:value={note}></textarea>
      </label>
    {/if}
    <div class="actions">
      <button type="button" disabled={busy} onclick={cancelMove}>{tr("mini.cancel_action")}</button>
      <button type="submit" class="confirm-btn" class:terminal-btn={move.terminal} disabled={busy || (needsNote && !note.trim())}>
        {tr("mini.confirm_move", { label: move.label })}
      </button>
    </div>
  </form>
{:else if moreOpen && !confirmingRelease && !confirmingCancel}
  <div class="picker">
    {#if canRelease}
      <div class="review-note">{tr("mini.release_explain")}</div>
      <button type="button" disabled={busy} onclick={() => { confirmingRelease = true; }}>{tr("mini.release")}</button>
    {/if}
    <button type="button" class="danger-btn" disabled={busy} onclick={() => { confirmingCancel = true; }}>{tr("mini.cancel_bead")}</button>
  </div>
{:else if confirmingRelease}
  <div class="picker review-panel">
    <div class="review-head">
      <strong>{tr("mini.release")}</strong>
      <span class="rev-pill">{tr("mini.revision", { value: shortRev })}</span>
    </div>
    <p class="review-warn">{tr("mini.release_explain")}</p>
    <div class="actions">
      <button type="button" disabled={busy} onclick={cancelRelease}>{tr("mini.cancel_action")}</button>
      <button type="button" class="confirm-btn" disabled={busy} onclick={() => submit(undefined, "", revision)}>
        {tr("mini.confirm_release")}
      </button>
    </div>
  </div>
{:else if confirmingCancel}
  <form class="picker review-panel terminal-panel" onsubmit={(event) => {
    event.preventDefault();
    if (busy || !cancelReason.trim()) return;
    cancelBead(cancelReason.trim(), revision);
  }}>
    <div class="review-head">
      <strong>{tr("mini.cancel_bead_title")}</strong>
      <span class="rev-pill">{tr("mini.revision", { value: shortRev })}</span>
    </div>
    <p class="review-warn terminal-warn">{tr("mini.cancel_bead_warn")}</p>
    <label>
      {tr("mini.cancel_reason")}
      <textarea rows="2" maxlength="300" required disabled={busy}
        placeholder={tr("mini.cancel_reason_placeholder")} bind:value={cancelReason}></textarea>
    </label>
    <div class="actions">
      <button type="button" disabled={busy} onclick={cancelCancelPanel}>{tr("mini.cancel_action")}</button>
      <button type="submit" class="confirm-btn terminal-btn" disabled={busy || !cancelReason.trim()}>
        {tr("mini.confirm_cancel_bead")}
      </button>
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

  .review-panel {
    border-color: rgba(211, 96, 47, 0.45);
  }

  .terminal-panel {
    border-color: var(--fault);
  }

  .review-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    font-size: 13px;
  }

  .rev-pill, .dest-tag {
    font-family: var(--mono);
    font-size: 11px;
    color: var(--text-2);
  }

  .review-dest {
    font-family: var(--mono);
    font-size: 12px;
    color: var(--text);
  }

  .review-warn, .review-note {
    margin: 0;
    font-size: 12px;
    line-height: 1.38;
    color: var(--text-2);
  }

  .terminal-warn {
    color: var(--fault-text);
  }

  button, textarea {
    min-height: 44px;
    padding: 8px 11px;
    border: 1px solid var(--border);
    border-radius: 8px;
    background: var(--surface-2);
    color: var(--text);
    font: 550 .875rem var(--sans);
  }

  button { cursor: pointer; }
  button:disabled { opacity: 0.6; cursor: default; }

  .picker > button {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    text-align: left;
  }

  .secondary-btn {
    background: transparent;
    color: var(--text-2);
  }

  .hold-active {
    border-color: rgba(211, 96, 47, 0.5);
    color: var(--wait-text);
  }

  .danger-btn {
    border-color: rgba(229, 103, 90, 0.45);
    color: var(--fault-text);
  }

  .confirm-btn {
    border-color: rgba(211, 96, 47, 0.55);
    background: rgba(211, 96, 47, 0.18);
    color: var(--wait-text);
  }

  .terminal-btn {
    border-color: var(--fault);
    background: rgba(220, 76, 76, 0.18);
    color: var(--fault-text);
  }

  label { display: grid; gap: 6px; color: var(--text-2); font-size: 12px; }
  textarea { width: 100%; resize: vertical; font: 1rem/1.5 var(--sans); }
</style>
