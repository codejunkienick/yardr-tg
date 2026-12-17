<script lang="ts">
  // Worker terminal of a parcel's current stop. Only this wrapper holds the
  // two-tap Interrupt; the output itself is the shared read-only screen.
  import { RequestError, type Screen, type Translate } from "./api";
  import TerminalScreen from "./TerminalScreen.svelte";

  const pollIntervalMs = 3000;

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
  let confirmInterrupt = $state(false);
  let confirmUntil = 0;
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
      if (hidden) clearConfirm();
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
      if (!loading && !interrupting && !document.hidden) void fetchScreen(true);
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
      if (typeof result?.session !== "string" || !result.session || typeof result.lines !== "string") throw new Error("Invalid worker screen");
      if (screen?.session !== result.session) clearConfirm();
      failed = false;
      screen = result;
    } catch (err) {
      if (current.signal.aborted) return;
      clearConfirm();
      const ended = err instanceof RequestError && (err.status === 404 || err.expired);
      if (ended) live = false;
      if (ended || !silent || !screen) {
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
      loading = false;
      live = false;
      screen = undefined;
      clearConfirm();
    }
  }

  function toggleLive() {
    live = !live;
    onToggle();
    if (live && !loading) void fetchScreen(true);
  }

  async function onInterrupt() {
    if (interrupting || !open || hidden || !screen || loading || destroyed) return;
    if (!confirmInterrupt || performance.now() >= confirmUntil) {
      confirmUntil = performance.now() + 5000;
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
      if (err instanceof RequestError && (err.status === 404 || err.expired)) {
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
          <button type="button" class="peek-btn" class:live-on={live} disabled={interrupting} aria-pressed={live} onclick={toggleLive}>
            {tr("mini.peek_live")}
          </button>
          <button type="button" class="peek-btn" disabled={loading || interrupting} onclick={() => { onToggle(); void fetchScreen(false); }}>
            {tr("mini.refresh")}
          </button>
          {#if screen}
            <button type="button" class="peek-btn peek-danger" class:interrupt-arm={confirmInterrupt} disabled={interrupting || loading} onclick={onInterrupt}>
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
        <TerminalScreen lines={screen.lines} label={tr("mini.peek_terminal")} />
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
    font-size: 1rem;
    color: var(--text-2);
  }

  .stop-line strong {
    color: var(--text);
    font-weight: 560;
    font-size: 1rem;
  }

  .stop-mono {
    font-family: var(--mono);
    font-size: .875rem;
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
    font-size: .875rem;
    color: var(--muted);
    min-width: 0;
    overflow-wrap: anywhere;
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
    font: 600 .875rem var(--sans);
    min-height: 44px;
    padding: 5px 10px;
    cursor: pointer;
    max-width: 100%;
  }

  .peek-btn.live-on {
    border-color: var(--run-text);
    color: var(--run-text);
  }

  .peek-btn.peek-danger {
    margin-left: auto;
    border-color: var(--fault);
    color: var(--fault-text);
  }

  .peek-btn.interrupt-arm {
    background: var(--fault-text);
    color: var(--paper);
  }

  .peek-btn:disabled {
    color: var(--secondary);
    background: var(--inset);
    cursor: default;
  }

  .peek-status {
    font-size: .875rem;
    color: var(--text-2);
  }
</style>
