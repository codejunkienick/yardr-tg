<script lang="ts">
  import { onMount, tick } from "svelte";
  import {
    type InboxHookSource,
    inboxSourceDisplayName,
    normalizeHookStatus,
    type Translate,
  } from "./api";

  interface Props {
    sources: InboxHookSource[];
    partial: boolean;
    lang: string;
    tr: Translate;
    onClose: () => void;
  }

  let { sources, partial, lang, tr, onClose }: Props = $props();

  let dialogEl = $state<HTMLDialogElement>();
  let closeBtnEl = $state<HTMLButtonElement>();
  let footCloseBtnEl = $state<HTMLButtonElement>();

  onMount(() => {
    dialogEl?.showModal();
    void tick().then(() => closeBtnEl?.focus({ preventScroll: true }));
    return () => {
      if (dialogEl?.open) dialogEl.close();
    };
  });

  function onKeyDown(e: KeyboardEvent) {
    if (e.key === "Escape") {
      e.preventDefault();
      e.stopPropagation();
      onClose();
      return;
    }
    if (e.key !== "Tab") return;
    const focusables = [closeBtnEl, footCloseBtnEl].filter(
      (el): el is HTMLButtonElement => Boolean(el && !el.disabled),
    );
    if (focusables.length === 0) return;
    const first = focusables[0];
    const last = focusables[focusables.length - 1];
    const active = document.activeElement;
    if (e.shiftKey) {
      if (active === first || !dialogEl?.contains(active)) {
        e.preventDefault();
        last.focus({ preventScroll: true });
      }
    } else if (active === last || !dialogEl?.contains(active)) {
      e.preventDefault();
      first.focus({ preventScroll: true });
    }
  }

  function formatTime(iso: string | undefined): string {
    if (!iso) return "";
    const ms = Date.parse(iso);
    if (Number.isNaN(ms)) return "";
    try {
      return new Intl.DateTimeFormat(lang || "en", {
        month: "short",
        day: "numeric",
        hour: "2-digit",
        minute: "2-digit",
      }).format(new Date(ms));
    } catch {
      return "";
    }
  }

  function statusLine(src: InboxHookSource): { text: string; fault: boolean } {
    const status = normalizeHookStatus(src.status);
    const label = tr(`mini.inbox_status_${status}`);
    if (status === "blocked" || status === "refused") {
      const at = formatTime(src.refused_at);
      return { text: at ? `${label} · ${at}` : label, fault: true };
    }
    if (status === "accepted") {
      const at = formatTime(src.accepted_at);
      return { text: at ? `${label} · ${at}` : label, fault: false };
    }
    return { text: label, fault: false };
  }

  function subtitleFor(src: InboxHookSource): string {
    const status = normalizeHookStatus(src.status);
    if (status === "unknown") {
      return tr("mini.inbox_sources_no_data");
    }
    if ((status === "refused" || status === "blocked") && src.accepted_at) {
      const at = formatTime(src.accepted_at);
      if (at) return tr("mini.inbox_sources_last_accepted", { time: at });
    }
    return src.source;
  }
</script>

<dialog
  bind:this={dialogEl}
  class="sheet-backdrop"
  aria-labelledby="sources-sheet-title"
  oncancel={(e) => {
    e.preventDefault();
    onClose();
  }}
  onkeydown={onKeyDown}
>
  <button
    type="button"
    class="backdrop-dismiss"
    tabindex="-1"
    aria-label={tr("mini.inbox_close")}
    onclick={onClose}
  ></button>
  <div class="sheet">
    <div class="sheet-head">
      <h2 id="sources-sheet-title">{tr("mini.inbox_sources_title")}</h2>
      <button
        type="button"
        class="icon-btn"
        bind:this={closeBtnEl}
        aria-label={tr("mini.inbox_close")}
        onclick={onClose}
      >
        <svg viewBox="0 0 24 24" aria-hidden="true">
          <path d="M6 6l12 12M18 6 6 18" />
        </svg>
      </button>
    </div>

    <div class="sheet-body">
      <p class="sheet-note">{tr("mini.inbox_sources_note")}</p>

      {#if partial}
        <div class="partial-note" role="status">
          {tr("mini.inbox_sources_partial_note")}
        </div>
      {/if}

      {#if sources.length === 0}
        <p class="empty-note">{tr("mini.inbox_sources_empty")}</p>
      {:else}
        <ul class="source-list">
          {#each sources as src (src.key)}
            {@const st = statusLine(src)}
            <li class="delivery">
              <span class="stamp" aria-hidden="true">
                {#if src.source === "forgejo"}
                  <svg viewBox="0 0 24 24" aria-hidden="true">
                    <path d="M6 18V7a4 4 0 0 1 4-4h4m-4 10a4 4 0 0 1 4-4h3m-7 4a4 4 0 0 1-4 4" />
                    <circle cx="17" cy="3.5" r="2.3" />
                    <circle cx="19" cy="9" r="2.3" />
                    <circle cx="6" cy="20" r="2.3" />
                  </svg>
                {:else if src.source === "gh-webhook"}
                  <svg viewBox="0 0 24 24" aria-hidden="true">
                    <circle cx="12" cy="12" r="9.2" />
                    <path d="m8.6 12.2 2.3 2.3 4.6-4.8" />
                  </svg>
                {:else if src.source === "homelab-alerts"}
                  <svg viewBox="0 0 24 24" aria-hidden="true">
                    <rect x="3" y="4" width="18" height="6.5" rx="2" />
                    <rect x="3" y="13.5" width="18" height="6.5" rx="2" />
                    <path d="M7 7.25h.01M7 16.75h.01M11 7.25h6M11 16.75h6" />
                  </svg>
                {:else}
                  <svg viewBox="0 0 24 24" aria-hidden="true">
                    <path d="M3 12h4l2.5-6 4 12 2.5-6H21" />
                  </svg>
                {/if}
              </span>
              <div class="grow">
                <div class="caption">
                  <h3><bdi>{inboxSourceDisplayName(src.source, tr)}</bdi></h3>
                  <span class="status-val" class:fault={st.fault}>{st.text}</span>
                </div>
                <p class="sub"><bdi>{subtitleFor(src)}</bdi></p>
              </div>
            </li>
          {/each}
        </ul>
      {/if}
    </div>

    <div class="sheet-foot">
      <button type="button" class="close-btn" bind:this={footCloseBtnEl} onclick={onClose}>
        {tr("mini.inbox_close")}
      </button>
    </div>
  </div>
</dialog>

<style>
  .sheet-backdrop {
    position: fixed;
    inset: 0;
    z-index: 40;
    width: 100%;
    height: 100%;
    max-width: none;
    max-height: none;
    margin: 0;
    border: 0;
    color: inherit;
    background: rgba(0, 0, 0, 0.56);
    padding: calc(16px + var(--sa-t)) var(--sa-r) 0 var(--sa-l);
  }

  .sheet-backdrop[open] {
    display: flex;
    align-items: flex-end;
    justify-content: center;
  }

  .sheet-backdrop::backdrop {
    background: transparent;
  }

  .backdrop-dismiss {
    position: fixed;
    inset: 0;
    border: 0;
    padding: 0;
    background: transparent;
    cursor: default;
  }

  .sheet {
    position: relative;
    z-index: 1;
    width: 100%;
    max-width: 480px;
    max-height: min(82dvh, 620px);
    display: flex;
    flex-direction: column;
    background: var(--paper);
    overflow-wrap: anywhere;
    color: var(--text);
    border-top: 1px solid var(--border);
    border-radius: 18px 18px 0 0;
    padding: 16px 18px calc(16px + var(--sa-b));
    box-shadow: 0 -8px 28px rgba(0, 0, 0, 0.32);
  }

  .sheet-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
  }

  .sheet-head h2 {
    margin: 0;
    font-size: 1.25rem;
    font-weight: 700;
    letter-spacing: -0.02em;
  }

  .icon-btn {
    width: 44px;
    height: 44px;
    display: grid;
    place-items: center;
    border: 0;
    border-radius: 11px;
    background: transparent;
    color: var(--text-2);
    cursor: pointer;
    flex-shrink: 0;
  }

  .icon-btn svg {
    width: 20px;
    height: 20px;
    stroke: currentColor;
    stroke-width: 1.9;
    fill: none;
    stroke-linecap: round;
    stroke-linejoin: round;
  }

  .sheet-note {
    margin: 6px 0 0;
    font-size: 0.9375rem;
    line-height: 1.48;
    color: var(--text-2);
  }

  .partial-note {
    margin-top: 12px;
    padding: 9px 11px;
    border-radius: 10px;
    background: var(--wait-tint);
    border: 1px solid var(--wait-border);
    color: var(--wait-text);
    font-size: 0.9375rem;
    line-height: 1.42;
  }

  .sheet-body {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
    margin-top: 8px;
  }

  .empty-note {
    margin: 18px 0;
    font-size: 0.9375rem;
    color: var(--muted);
    text-align: center;
  }

  .source-list {
    list-style: none;
    margin: 0;
    padding: 0;
  }

  .delivery {
    display: flex;
    align-items: center;
    gap: 12px;
    padding: 14px 0;
    border-bottom: 1px solid var(--border-dim);
  }

  .delivery:last-child {
    border-bottom: 0;
  }

  .stamp {
    width: 38px;
    height: 38px;
    border-radius: 11px;
    background: var(--surface);
    border: 1px solid var(--border);
    color: var(--text);
    display: grid;
    place-items: center;
    flex-shrink: 0;
  }

  .stamp svg {
    width: 20px;
    height: 20px;
    stroke: currentColor;
    stroke-width: 1.8;
    fill: none;
    stroke-linecap: round;
    stroke-linejoin: round;
  }

  .grow {
    flex: 1;
    min-width: 0;
  }

  .caption {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: 6px 10px;
    flex-wrap: wrap;
  }

  .caption h3 {
    margin: 0;
    font-size: 1.0rem;
    font-weight: 650;
    color: var(--text);
    overflow-wrap: anywhere;
  }

  .status-val {
    font-size: 0.9375rem;
    font-weight: 580;
    font-variant-numeric: tabular-nums;
    color: var(--text);
    overflow-wrap: anywhere;
  }

  .status-val.fault {
    color: var(--fault-text);
  }

  .sub {
    margin: 3px 0 0;
    font-size: 0.9375rem;
    color: var(--muted);
    overflow-wrap: anywhere;
  }

  .sheet-foot {
    margin-top: 14px;
    flex-shrink: 0;
  }

  .close-btn {
    width: 100%;
    min-height: 46px;
    padding: 10px 16px;
    border: 1px solid var(--border);
    border-radius: 12px;
    background: var(--surface);
    color: var(--text);
    font: 620 1rem var(--sans);
    cursor: pointer;
  }

  @media (min-width: 821px) {
    .sheet-backdrop {
      padding: calc(24px + var(--sa-t)) var(--sa-r) var(--sa-b) var(--sa-l);
    }

    .sheet-backdrop[open] {
      align-items: center;
    }

    .sheet {
      border: 1px solid var(--border);
      border-radius: 16px;
      padding-bottom: 18px;
      box-shadow: 0 18px 44px rgba(0, 0, 0, 0.36);
    }
  }

  @media (max-width: 355px) {
    .sheet {
      padding-inline: 14px;
    }

    .delivery {
      gap: 10px;
    }

    .stamp {
      width: 34px;
      height: 34px;
    }
  }
</style>
