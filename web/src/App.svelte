<script lang="ts">
  import { onMount } from "svelte";
  import { fade } from "svelte/transition";
  import LinesView from "./LinesView.svelte";
  import ParcelDetail from "./ParcelDetail.svelte";
  import ParcelList from "./ParcelList.svelte";
  import StatusBanner from "./StatusBanner.svelte";
  import { MiniState } from "./state.svelte";
  import { backButton, haptic, matchTelegramChrome, webApp } from "./telegram";

  let { openTelegram, unavailable }: { openTelegram: string; unavailable: string } = $props();
  const s = new MiniState();
  const { tr } = s;
  const reduceMotion = matchMedia("(prefers-reduced-motion: reduce)");
  const viewFade = { duration: reduceMotion.matches ? 0 : 120 };

  $effect(() => {
    if (s.detailID || s.tab !== "parcels") backButton?.show();
    else backButton?.hide();
  });

  onMount(() => {
    const stop = s.run();
    backButton?.onClick(s.goBack);
    matchTelegramChrome();
    webApp?.ready();
    webApp?.expand();
    return () => {
      stop();
      backButton?.offClick(s.goBack);
      backButton?.hide();
    };
  });
</script>

{#if !s.bootstrap}
  <div class="status" role="status">
    <span class="status-mark" aria-hidden="true"><span class="parcel-mark"></span></span>
    {#if s.launchError}
      <p>{unavailable}</p>
    {:else if !s.initData}
      <p>{openTelegram}</p>
    {/if}
  </div>
{:else}
  <div class="app">
    {#if s.detailID}
      <header class="topbar">
        <button type="button" class="back-btn" onclick={() => { haptic?.selectionChanged(); s.goBack(); }}>
          <span aria-hidden="true">‹</span>
          {s.backLabel}
        </button>
        {#if s.eta}<span class="eta-pill">{s.eta}</span>{/if}
      </header>
    {:else}
      <header class="topbar">
        <div class="topbar-title">
          <strong id="view-title">{s.title}</strong>
          <small>{s.yardMeta}</small>
        </div>
        <button type="button" class="icon-btn" aria-label={tr("mini.refresh")} onclick={s.retry}>↻</button>
      </header>
    {/if}

    {#if s.issue}
      <StatusBanner issue={s.issue} cached={s.hasContent} {tr} retry={s.retry} />
    {/if}

    <!-- Exactly one view (and so one <main>) is in the DOM at a time. -->
    {#if s.detailID}
      <main class="content" in:fade={viewFade}>
        {#if s.detail}
          <ParcelDetail detail={s.detail} {tr} loadMedia={s.api.media} loadScreen={s.api.screen} now={s.now} lang={s.lang}
            writeBead={s.writeBead} writing={s.writing} openAsk={s.openAsk} openingAsk={s.openingAsk} openingCardID={s.openingCardID}
            bind:mediaIndex={s.mediaIndex} reduceMotion={reduceMotion.matches} onToggle={() => haptic?.selectionChanged()} />
        {:else if !s.detailIssue}
          <div class="empty-card" role="status">{tr("mini.loading")}</div>
        {/if}
      </main>
    {:else if s.tab === "parcels"}
      <ParcelList home={s.home} now={s.now} lang={s.lang} filter={s.filter} sort={s.sort} {tr}
        selectFilter={s.selectFilter} selectSort={s.selectSort} openDetail={s.openDetail}
        fadeDuration={viewFade.duration} error={!!s.homeIssue} />
    {:else}
      <LinesView home={s.home} {tr} openDetail={s.openDetail} fadeDuration={viewFade.duration} error={!!s.homeIssue} />
    {/if}

    {#if s.toast}
      <div class="toast" role="status">{s.toast}</div>
    {/if}

    {#if s.detailID}
      <div class="actionbar">
        {#if s.firstAsk}
          {@const ask = s.firstAsk}
          <button type="button" class="action-btn ask-wait" disabled={s.openingAsk} onclick={() => s.openAsk(ask.card_id)}>
            {s.openingCardID === ask.card_id
              ? tr("mini.opening_ask")
              : s.openAsks.length > 1
                ? tr("mini.open_ask_num", { n: ask.ask })
                : tr("mini.open_ask")}
          </button>
        {/if}
        <button type="button" class="action-btn" onclick={s.askYardmaster}>{tr("mini.ask_yardmaster")}</button>
      </div>
    {:else}
      <nav class="tabbar" aria-labelledby="view-title">
        <button type="button" class="tab" aria-current={s.tab === "parcels" ? "page" : undefined} onclick={() => s.selectTab("parcels")}>
          <span class="parcel-mark" aria-hidden="true"></span>{tr("mini.parcels")}
        </button>
        <button type="button" class="tab" aria-current={s.tab === "lines" ? "page" : undefined} onclick={() => s.selectTab("lines")}>
          <span class="lines-mark" aria-hidden="true"></span>{tr("mini.lines")}
        </button>
      </nav>
    {/if}
  </div>
{/if}

<style>
  .app {
    display: flex;
    flex-direction: column;
    flex: 1;
    min-height: 0;
    height: 100dvh;
  }

  .topbar {
    padding: calc(env(safe-area-inset-top) + 12px) 14px 10px;
    border-bottom: 1px solid var(--border-dim);
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    background: var(--bg);
    flex-shrink: 0;
  }

  .topbar-title {
    display: flex;
    align-items: baseline;
    gap: 8px;
    min-width: 0;
  }

  .topbar-title strong {
    font-size: 17px;
    font-weight: 650;
    letter-spacing: -0.015em;
  }

  .topbar-title small {
    font-size: 12px;
    color: var(--muted);
    font-family: var(--mono);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .icon-btn, .back-btn {
    border: 1px solid var(--border);
    background: var(--surface);
    color: var(--text-2);
    border-radius: 8px;
    font: 500 13px var(--sans);
    padding: 5px 10px;
    cursor: pointer;
    display: inline-flex;
    align-items: center;
    gap: 5px;
  }

  .back-btn {
    border-color: transparent;
    background: transparent;
    padding: 4px 6px 4px 0;
    font-size: 13.5px;
  }

  /* Toast */
  .toast {
    margin: 0 12px 8px;
    padding: 8px 11px;
    border-radius: 8px;
    background: var(--surface-2);
    border: 1px solid var(--border);
    color: var(--text);
    font-size: 12px;
    text-align: center;
    flex-shrink: 0;
  }

  /* Bottom tab bar */
  .tabbar {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 8px;
    padding: 7px 12px calc(env(safe-area-inset-bottom) + 10px);
    border-top: 1px solid var(--border);
    background: #181A1B;
    flex-shrink: 0;
  }

  .tab {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 7px;
    min-height: 38px;
    padding: 6px 10px;
    border: 0;
    border-radius: 8px;
    background: transparent;
    color: var(--text-2);
    font: 600 12.5px var(--sans);
    cursor: pointer;
  }

  .tab[aria-current="page"] {
    background: var(--surface-2);
    color: var(--text);
  }

  /* Bottom contextual action bar */
  .actionbar {
    border-top: 1px solid var(--border);
    background: #181A1B;
    padding: 8px 12px calc(env(safe-area-inset-bottom) + 11px);
    display: flex;
    gap: 8px;
    flex-shrink: 0;
  }

  .action-btn {
    flex: 1;
    min-height: 40px;
    padding: 8px 10px;
    border-radius: 9px;
    font: 600 12.5px var(--sans);
    text-align: center;
    border: 1px solid var(--border);
    background: var(--surface-2);
    color: var(--text);
    cursor: pointer;
  }

  .action-btn:disabled { opacity: 0.6; cursor: default; }

  .action-btn.ask-wait {
    border-color: rgba(211, 96, 47, 0.55);
    color: #F4B39A;
    background: rgba(211, 96, 47, 0.14);
  }
</style>
