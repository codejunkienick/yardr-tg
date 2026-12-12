<script lang="ts">
  import type { Screen, Translate } from "./api";

  let { bead, tr, loadScreen, onToggle }: {
    bead: string;
    tr: Translate;
    loadScreen: (bead: string, signal: AbortSignal) => Promise<Screen>;
    onToggle: () => void;
  } = $props();

  let open = $state(false);
  let loading = $state(false);
  let failed = $state(false);
  let screen = $state<Screen>();
  let request: AbortController | undefined;
  const meta = $derived([screen?.model, screen?.session].filter(Boolean).join(" · "));

  async function fetch() {
    request?.abort();
    const current = new AbortController();
    request = current;
    loading = true;
    failed = false;
    try {
      const result = await loadScreen(bead, current.signal);
      if (current.signal.aborted) return;
      screen = result;
    } catch {
      if (!current.signal.aborted) {
        failed = true;
        screen = undefined;
      }
    } finally {
      if (!current.signal.aborted) loading = false;
    }
  }

  function toggle() {
    open = !open;
    onToggle();
    if (open) void fetch();
    else request?.abort();
  }
</script>

<div class="peek">
  <button type="button" class="peek-toggle" aria-expanded={open} onclick={toggle}>
    <span class="stop-line">
      <strong>{tr("mini.peek_terminal")}</strong><span class="stop-mono" aria-hidden="true">{open ? "▾" : "▸"}</span>
    </span>
  </button>
  {#if open}
    <div class="peek-card">
      <div class="peek-bar">
        <span class="peek-meta">{meta}</span>
        <button type="button" class="peek-refresh" disabled={loading} onclick={() => { onToggle(); void fetch(); }}>
          {tr("mini.refresh")}
        </button>
      </div>
      {#if loading && !screen}
        <div class="peek-status">{tr("mini.loading")}</div>
      {:else if failed}
        <div class="peek-status">{tr("mini.unavailable")}</div>
      {:else if screen}
        <pre class="peek-screen">{screen.lines}</pre>
      {/if}
    </div>
  {/if}
</div>

<style>
  .peek-toggle {
    width: 100%;
    min-height: 42px;
    padding: 0;
    border: 0;
    border-radius: 6px;
    background: transparent;
    color: inherit;
    font: inherit;
    text-align: left;
    cursor: pointer;
    display: flex;
    align-items: center;
  }

  .stop-line {
    width: 100%;
    display: flex;
    justify-content: space-between;
    align-items: center;
    gap: 8px;
    font-size: 12.5px;
    color: var(--text-2);
  }

  .stop-line strong {
    color: var(--text);
    font-weight: 560;
    font-size: 12.5px;
  }

  .stop-mono {
    font-family: var(--mono);
    font-size: 11px;
    color: var(--muted);
    white-space: nowrap;
    flex-shrink: 0;
  }

  .peek-card {
    margin-top: 6px;
    background: var(--surface-inset);
    border: 1px solid var(--border);
    border-radius: 8px;
    padding: 8px 9px;
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .peek-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
  }

  .peek-meta {
    font-family: var(--mono);
    font-size: 10.5px;
    color: var(--muted);
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .peek-refresh {
    border: 1px solid var(--border);
    background: var(--surface-2);
    color: var(--text-2);
    border-radius: 6px;
    font: 500 12px var(--sans);
    min-height: 40px;
    padding: 6px 12px;
    cursor: pointer;
    flex-shrink: 0;
  }

  .peek-refresh:disabled {
    opacity: 0.6;
    cursor: default;
  }

  .peek-status {
    font-size: 11.5px;
    color: var(--text-2);
  }

  .peek-screen {
    margin: 0;
    font-family: var(--mono);
    font-size: 10.5px;
    line-height: 1.42;
    color: var(--text-2);
    white-space: pre;
    overflow: auto;
    max-height: 220px;
  }
</style>
