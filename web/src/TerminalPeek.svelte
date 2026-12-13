<script lang="ts">
  import { tick } from "svelte";
  import { RequestError, type Screen, type Translate } from "./api";

  const pollIntervalMs = 3000;
  const nearBottomPx = 24;

  let { bead, tr, loadScreen, interruptSession, onToggle }: {
    bead: string;
    tr: Translate;
    loadScreen: (bead: string, signal: AbortSignal) => Promise<Screen>;
    interruptSession: (bead: string) => Promise<void>;
    onToggle: () => void;
  } = $props();

  let open = $state(false);
  let live = $state(false);
  let hidden = $state(typeof document !== "undefined" ? document.hidden : false);
  let loading = $state(false);
  let failed = $state(false);
  let screen = $state<Screen>();
  let screenEl = $state<HTMLPreElement>();
  let confirmInterrupt = $state(false);
  let interrupting = $state(false);
  let interruptStatus = $state("");
  let request: AbortController | undefined;
  let confirmTimer: ReturnType<typeof setTimeout> | undefined;
  let statusTimer: ReturnType<typeof setTimeout> | undefined;
  let destroyed = false;
  const meta = $derived([screen?.model, screen?.session].filter(Boolean).join(" · "));

  function clearConfirm() {
    confirmInterrupt = false;
    clearTimeout(confirmTimer);
    confirmTimer = undefined;
  }

  $effect(() => {
    const onVisibility = () => {
      hidden = document.hidden;
    };
    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      destroyed = true;
      document.removeEventListener("visibilitychange", onVisibility);
      request?.abort();
      clearTimeout(confirmTimer);
      clearTimeout(statusTimer);
    };
  });

  $effect(() => {
    if (!open || !live || hidden) return;
    const timer = setInterval(() => {
      if (!loading) void fetchScreen(true);
    }, pollIntervalMs);
    return () => clearInterval(timer);
  });

  async function fetchScreen(silent = false) {
    request?.abort();
    const current = new AbortController();
    request = current;
    loading = true;
    if (!silent) failed = false;
    try {
      const result = await loadScreen(bead, current.signal);
      if (current.signal.aborted) return;
      const wasNearBottom =
        !screenEl ||
        screenEl.scrollHeight - screenEl.scrollTop - screenEl.clientHeight <= nearBottomPx;
      failed = false;
      screen = result;
      if (wasNearBottom) {
        await tick();
        if (!current.signal.aborted && screenEl) {
          screenEl.scrollTop = screenEl.scrollHeight;
        }
      }
    } catch (err) {
      if (current.signal.aborted) return;
      if (err instanceof RequestError && err.status === 404) {
        live = false;
        failed = true;
        screen = undefined;
        clearConfirm();
      } else if (!silent || !screen) {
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
    if (open) {
      void fetchScreen(false);
    } else {
      request?.abort();
      clearConfirm();
    }
  }

  function toggleLive() {
    live = !live;
    onToggle();
    if (live && !loading) void fetchScreen(true);
  }

  async function onInterrupt() {
    if (interrupting) return;
    if (!confirmInterrupt) {
      confirmInterrupt = true;
      interruptStatus = "";
      onToggle();
      clearTimeout(confirmTimer);
      confirmTimer = setTimeout(() => {
        confirmInterrupt = false;
        confirmTimer = undefined;
      }, 5000);
      return;
    }
    clearConfirm();
    interrupting = true;
    onToggle();
    try {
      await interruptSession(bead);
      if (destroyed) return;
      interruptStatus = tr("mini.peek_interrupted");
      clearTimeout(statusTimer);
      statusTimer = setTimeout(() => {
        interruptStatus = "";
        statusTimer = undefined;
      }, 3000);
      if (open && !hidden) void fetchScreen(true);
    } catch (err) {
      if (destroyed) return;
      if (err instanceof RequestError && err.status === 404) {
        live = false;
        failed = true;
        screen = undefined;
      } else {
        interruptStatus = tr("mini.unavailable");
        clearTimeout(statusTimer);
        statusTimer = setTimeout(() => {
          interruptStatus = "";
          statusTimer = undefined;
        }, 4000);
      }
    } finally {
      interrupting = false;
    }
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
        <div class="peek-actions">
          <button type="button" class="peek-btn" class:live-on={live} aria-pressed={live} onclick={toggleLive}>
            {tr("mini.peek_live")}
          </button>
          <button type="button" class="peek-btn" disabled={loading} onclick={() => { onToggle(); void fetchScreen(false); }}>
            {tr("mini.refresh")}
          </button>
          {#if screen}
            <button type="button" class="peek-btn peek-danger" class:interrupt-arm={confirmInterrupt} disabled={interrupting} onclick={onInterrupt}>
              {tr(confirmInterrupt ? "mini.peek_interrupt_confirm" : "mini.peek_interrupt")}
            </button>
          {/if}
        </div>
      </div>
      {#if interruptStatus}
        <div class="peek-status" role="status">{interruptStatus}</div>
      {/if}
      {#if loading && !screen}
        <div class="peek-status">{tr("mini.loading")}</div>
      {:else if failed}
        <div class="peek-status">{tr("mini.unavailable")}</div>
      {:else if screen}
        <pre class="peek-screen" bind:this={screenEl}>{screen.lines}</pre>
      {/if}
    </div>
  {/if}
</div>

<style>
  .peek-toggle {
    width: 100%;
    min-height: 44px;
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
    flex-wrap: wrap;
    gap: 6px 8px;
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

  .peek-actions {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 6px;
    margin-left: auto;
  }

  .peek-btn {
    border: 1px solid var(--border);
    background: var(--surface-2);
    color: var(--text-2);
    border-radius: 6px;
    font: 500 12px var(--sans);
    min-height: 44px;
    padding: 5px 10px;
    cursor: pointer;
    flex-shrink: 0;
  }

  .peek-btn.live-on {
    border-color: var(--run);
    color: var(--run);
  }

  .peek-btn.peek-danger {
    margin-left: 14px;
    border-color: var(--fault);
    color: var(--fault-text);
  }

  .peek-btn.interrupt-arm {
    background: var(--fault);
    color: var(--bg, #fff);
  }

  .peek-btn:disabled {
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
    white-space: pre-wrap;
    overflow-wrap: anywhere;
    overflow: auto;
    max-height: 220px;
  }
</style>
