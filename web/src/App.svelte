<script lang="ts">
  import { onMount, tick } from "svelte";
  import { fade } from "svelte/transition";
  import { noteInActions } from "./api";
  import InboxView from "./InboxView.svelte";
  import KeyHelp from "./KeyHelp.svelte";
  import LinesView from "./LinesView.svelte";
  import { escapeBack } from "./listKeys";
  import ParcelDetail from "./ParcelDetail.svelte";
  import ParcelList from "./ParcelList.svelte";
  import StatusBanner from "./StatusBanner.svelte";
  import { MiniState } from "./state.svelte";
  import { backButton, expandForPlatform, haptic, watchTelegramTheme, webApp } from "./telegram";

  let { openTelegram, unavailable }: { openTelegram: string; unavailable: string } = $props();
  const s = new MiniState();
  const { tr } = s;
  const reduceMotion = matchMedia("(prefers-reduced-motion: reduce)");
  const viewFade = { duration: reduceMotion.matches ? 0 : 120 };
  let helpOpen = $state(false);
  let composingNote = $state(false);
  let inboxBtnEl = $state<HTMLButtonElement>();
  // From 821 px a parcel opened from the queue reads beside it; below, the
  // reader replaces the queue. The same reader instance serves both.
  const wideQuery = matchMedia("(min-width: 821px)");
  let wide = $state(wideQuery.matches);
  const split = $derived(wide && s.tab === "parcels" && !s.inboxOpen && !!s.detailID);
  const listChrome = $derived(!s.inboxOpen && (!s.detailID || split));

  // A note draft never follows the reader to another parcel.
  $effect.pre(() => {
    void s.detailID;
    composingNote = false;
  });

  $effect(() => {
    if (s.detailID || s.inboxOpen || s.sortOpen || s.tab !== "parcels") backButton?.show();
    else backButton?.hide();
  });

  $effect(() => {
    if (
      !s.inboxOpen &&
      !s.detailID &&
      s.tab === "parcels" &&
      s.returnFocusInboxBtn &&
      inboxBtnEl
    ) {
      s.returnFocusInboxBtn = false;
      void tick().then(() => inboxBtnEl?.focus({ preventScroll: true }));
    }
  });

  onMount(() => {
    const stop = s.run();
    const stopTheme = watchTelegramTheme();
    const onWide = (e: MediaQueryListEvent) => { wide = e.matches; };
    wideQuery.addEventListener("change", onWide);
    backButton?.onClick(s.goBack);
    webApp?.ready();
    expandForPlatform(webApp);
    return () => {
      stop();
      stopTheme();
      wideQuery.removeEventListener("change", onWide);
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
  <div class="app" class:wide={listChrome}>
    {#if listChrome}
      <header class="topbar">
        <div class="topbar-title">
          <div class="topbar-row">
            <strong id="view-title">{s.title}</strong>
            {#if s.yardMeta}<small>{s.yardMeta}</small>{/if}
          </div>
          {#if s.updatedLabel && !split}<span class="updated-meta">{s.updatedLabel}</span>{/if}
        </div>
        <div class="topbar-actions">
          {#if s.tab === "parcels"}
            <button
              type="button"
              class="inbox-btn"
              bind:this={inboxBtnEl}
              onclick={() => s.openInbox()}
            >
              <svg viewBox="0 0 24 24" aria-hidden="true">
                <path d="M2 13h6l2 3h4l2-3h6M3 11l3-7h12l4 9v7H2v-7l1-2Z" />
              </svg>
              <span>{tr("mini.inbox_title")}</span>
            </button>
          {/if}
          {#if !split}{@render refreshBtn()}{/if}
        </div>
      </header>
    {/if}

    {#if s.issue && !s.detailID}
      <StatusBanner issue={s.issue} cached={s.hasContent} {tr} retry={s.retry} />
    {/if}

    <!-- Exactly one <main> is in the DOM at a time. -->
    {#if s.inboxOpen}
      <InboxView
        inbox={s.inbox}
        filtered={s.inboxFiltered}
        counts={s.inboxCounts}
        filter={s.inboxFilter}
        inboxScope={s.inboxScope}
        selectedKey={s.inboxSelectedKey}
        selectedItem={s.inboxSelectedItem}
        sourcesOpen={s.inboxSourcesOpen}
        wide={s.inboxWide}
        loading={s.inboxLoading}
        issue={s.inboxIssue}
        askStale={s.inboxSelectedAskStale}
        updatedLabel={s.updatedLabel}
        now={s.now}
        lang={s.lang}
        openingAsk={s.openingAsk}
        openingCardID={s.openingCardID}
        scrollTop={s.inboxScrollTop}
        focusKey={s.inboxFocusKey}
        returnFocusSourcesBtn={s.returnFocusSourcesBtn}
        fadeDuration={viewFade.duration}
        {tr}
        onWideChange={(next) => { s.inboxWide = next; }}
        onScrollChange={(top) => { s.inboxScrollTop = top; }}
        onFocusRestored={() => { s.inboxFocusKey = ""; }}
        onSourcesFocusRestored={() => { s.returnFocusSourcesBtn = false; }}
        selectFilter={s.selectInboxFilter}
        selectScope={s.selectInboxScope}
        selectItem={s.selectInboxItem}
        closeItem={s.closeInboxItem}
        openSources={s.openInboxSources}
        closeSources={s.closeInboxSources}
        onBack={() => { haptic?.selectionChanged(); s.goBack(); }}
        onRefresh={s.retry}
        openAskFor={s.openAskFor}
      />
    {:else if s.tab === "lines" && !s.detailID}
      <LinesView home={s.home} now={s.now} lang={s.lang} {tr} openDetail={s.selectParcel} onHelp={() => { helpOpen = true; }} fadeDuration={viewFade.duration} error={!!s.homeIssue}
        bind:expanded={s.linesBacklog} bind:landings={s.linesLandings} bind:quotaManual={s.linesQuota} focusID={s.parcelFocusID} onFocusRestored={() => { s.parcelFocusID = ""; }}
        section={s.linesSection} selectSection={s.selectLinesSection} crew={s.crew} timers={s.timers} showTimers={s.showTimers} crewFocus={s.crewFocus} onCrewFocused={() => (s.crewFocus = "")} bind:depotsScroll={s.linesDepotsScroll}
        lineReader={s.lineReader} onCloseReader={s.closeLineReader} {wide} />
    {:else}
      <main class="stage" class:split>
        {#if s.tab === "parcels" && (split || !s.detailID)}
          <ParcelList home={s.home} now={s.now} lang={s.lang} filter={s.filter} sort={s.sort} {tr}
            compact={split || undefined} queueLabel={split ? s.queueLabel : ""} pending={s.homeLoading}
            selectFilter={s.selectFilter} selectSort={s.selectSort} openDetail={s.selectParcel}
            bind:selectedID={s.parcelSelectedID} bind:sortOpen={s.sortOpen}
            focusID={s.parcelFocusID} scrollTop={s.parcelScrollTop}
            onFocusRestored={() => { s.parcelFocusID = ""; }} onScrollChange={(top) => { s.parcelScrollTop = top; }}
            fadeDuration={viewFade.duration} error={!!s.homeIssue} onHelp={() => { helpOpen = true; }} />
        {/if}
        {#if s.detailID}
          {@const closes = split && !s.detailStack.length}
          <section class="reader reader-region" aria-label={s.detail?.title || s.detailID} in:fade={viewFade}>
            <header class="topbar reader-bar">
              <button type="button" class="back-btn" onclick={() => { haptic?.selectionChanged(); s.goBack(); }}>
                <span aria-hidden="true">{closes ? "×" : "‹"}</span>
                <span class="back-label">{closes ? tr("mini.close_parcel") : s.backLabel}</span>
              </button>
              <div class="topbar-actions">
                {#if s.updatedLabel}<span class="updated-meta">{s.updatedLabel}</span>{/if}
                {@render refreshBtn()}
              </div>
            </header>
            {#if s.issue}
              <StatusBanner issue={s.issue} cached={s.hasContent} {tr} retry={s.retry} />
            {/if}
            <div class="content reader-body">
              {#if s.detail}
                <!-- Another parcel is a new instance: no draft, confirmation, media or terminal carries over. -->
                {@const acts = s.actionsFor(s.detail.id)}
                {#key s.detail.id}
                  <ParcelDetail detail={s.detail} {tr} loadMedia={s.api.media} loadScreen={s.api.screen} interruptSession={s.api.interrupt} now={s.now} lang={s.lang}
                    writeBead={acts.writeBead} addNote={acts.addNote} toggleHold={acts.toggleHold} cancelBead={acts.cancelBead}
                    writing={s.writing} openAsk={acts.openAsk} openingAsk={s.openingAsk} openingCardID={s.openingCardID}
                    openDetail={s.openDetail}
                    bind:mediaIndex={s.mediaIndex} bind:mediaCompare={s.mediaCompare} bind:mediaNoteOpen={s.mediaNoteOpen} bind:composingNote reduceMotion={reduceMotion.matches} onToggle={() => haptic?.selectionChanged()} />
                {/key}
              {:else if !s.detailIssue}
                <div class="empty-card" role="status">{tr("mini.loading")}</div>
              {/if}
            </div>
            {@render toastBar()}
            <div class="actionbar">
              {#if s.detail && !noteInActions(s.detail)}
                <button type="button" class="action-btn" disabled={s.writing} aria-expanded={composingNote}
                  onclick={() => { composingNote = !composingNote; }}>{tr("mini.note_btn")}</button>
              {/if}
              <button type="button" class="action-btn" onclick={s.askYardmaster}>{tr("mini.ask_yardmaster")}</button>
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
            </div>
          </section>
        {/if}
      </main>
    {/if}

    {#if !s.detailID}{@render toastBar()}{/if}

    <!-- After the content: DOM order matches the mobile visual order, so Tab
         walks header, content, then the bottom tabs. Wide screens pull the
         tabs back under the header with order. -->
    {#if listChrome}
      <nav class="tabbar" aria-labelledby="view-title">
        <button type="button" class="tab" aria-current={s.tab === "parcels" ? "page" : undefined} onclick={() => s.selectTab("parcels")}>
          <span class="parcel-mark" aria-hidden="true"></span>{tr("mini.parcels")}
        </button>
        <button type="button" class="tab" aria-current={s.tab === "lines" ? "page" : undefined} onclick={() => s.selectTab("lines")}>
          <span class="lines-mark" aria-hidden="true"></span>{tr("mini.lines")}
        </button>
      </nav>
    {/if}

    {#if helpOpen}
      <KeyHelp {tr} onclose={() => { helpOpen = false; }} />
    {/if}
  </div>
{/if}

{#snippet refreshBtn()}
  <button type="button" class="icon-btn" class:spinning={s.loading} aria-label={tr("mini.refresh")} onclick={s.retry}>
    <span class="spin-glyph" aria-hidden="true">↻</span>
  </button>
{/snippet}

{#snippet toastBar()}
  {#if s.toast}
    <div class="toast" class:toast-with-action={!!s.toastAction} role="status">
      <span>{s.toast}</span>
      {#if s.toastAction}
        <button type="button" class="toast-action" disabled={s.writing} onclick={s.runToastAction}>
          {s.toastAction.label}
        </button>
      {/if}
    </div>
  {/if}
{/snippet}

<svelte:window onkeydown={(e) => { if (s.bootstrap) escapeBack(e, s.goBack); }} />

<style>
  .app {
    display: flex;
    flex-direction: column;
    flex: 1;
    min-height: 0;
    height: var(--tg-viewport-stable-height, 100dvh);
  }

  .topbar {
    padding: calc(var(--sa-t) + 8px) 14px 8px;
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
    flex-direction: column;
    gap: 1px;
    min-width: 0;
  }

  .topbar-row {
    display: flex;
    align-items: baseline;
    gap: 8px;
    min-width: 0;
  }

  .topbar-title strong {
    font-size: 16px;
    font-weight: 650;
    letter-spacing: -0.015em;
  }

  .topbar-title small {
    font-size: 12.5px;
    color: var(--muted);
    font-family: var(--mono);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .topbar-actions {
    display: inline-flex;
    align-items: center;
    gap: 8px;
    min-width: 0;
    flex-shrink: 0;
  }

  .updated-meta {
    font-size: 12px;
    font-variant-numeric: tabular-nums;
    color: var(--muted);
    font-family: var(--mono);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .icon-btn, .back-btn, .inbox-btn {
    border: 1px solid var(--border);
    background: var(--surface);
    color: var(--text-2);
    border-radius: 8px;
    font: 500 13px var(--sans);
    min-height: 44px;
    padding: 8px 12px;
    cursor: pointer;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 5px;
    flex-shrink: 0;
  }

  .inbox-btn {
    color: var(--text);
    font-weight: 600;
    gap: 6px;
  }

  .inbox-btn svg {
    width: 17px;
    height: 17px;
    stroke: currentColor;
    stroke-width: 1.85;
    fill: none;
    stroke-linecap: round;
    stroke-linejoin: round;
    flex-shrink: 0;
  }

  .icon-btn {
    min-width: 44px;
    padding: 0;
    font-size: 16px;
  }

  @keyframes spin {
    to { transform: rotate(360deg); }
  }

  .icon-btn.spinning .spin-glyph {
    display: inline-block;
    animation: spin 0.8s linear infinite;
  }

  .back-btn {
    border-color: transparent;
    background: transparent;
    padding: 8px 10px 8px 2px;
    font-size: 14px;
    flex: 0 1 auto;
    min-width: 0;
    max-width: 100%;
    justify-content: flex-start;
  }

  .back-label {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  /* One main for the queue and the reader; each owns its own scroll. */
  .stage {
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
    overflow: hidden;
  }

  .reader {
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
  }

  /* Toast */
  .toast {
    margin: 0 12px 8px;
    padding: 8px 11px;
    border-radius: 8px;
    background: var(--surface-2);
    border: 1px solid var(--border);
    color: var(--text);
    font-size: 13px;
    text-align: center;
    flex-shrink: 0;
  }

  .toast-with-action {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    text-align: left;
  }

  .toast-action {
    min-height: 44px;
    padding: 8px 12px;
    border: 1px solid rgba(211, 96, 47, 0.55);
    border-radius: 6px;
    background: rgba(211, 96, 47, 0.16);
    color: var(--wait-text);
    font: 600 13px var(--sans);
    cursor: pointer;
    flex-shrink: 0;
  }

  .toast-action:disabled { opacity: 0.6; cursor: default; }

  /* Two tabs: bottom bar on phones, under the header from 821 px. */
  .tabbar {
    order: 2;
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 8px;
    padding: 6px 12px calc(var(--sa-b) + 8px);
    border-top: 1px solid var(--border);
    background: var(--bar-bg);
    flex-shrink: 0;
  }

  .tab {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 7px;
    min-height: 44px;
    padding: 8px 10px;
    border: 0;
    border-radius: 8px;
    background: transparent;
    color: var(--text-2);
    font: 600 14px var(--sans);
    cursor: pointer;
  }

  .tab:active { background: var(--surface-press); }

  .tab[aria-current="page"] {
    background: var(--selected);
    color: var(--text);
    box-shadow: inset 0 2px 0 var(--accent);
  }

  /* Bottom contextual action bar */
  .actionbar {
    border-top: 1px solid var(--border);
    background: var(--bar-bg);
    padding: 8px 12px calc(var(--sa-b) + 10px);
    display: flex;
    gap: 8px;
    flex-shrink: 0;
  }

  .action-btn {
    flex: 1;
    min-height: 44px;
    padding: 9px 10px;
    border-radius: 9px;
    font: 600 14px var(--sans);
    text-align: center;
    border: 1px solid var(--border);
    background: var(--surface-2);
    color: var(--text);
    cursor: pointer;
  }

  .action-btn:disabled { opacity: 0.6; cursor: default; }

  .action-btn.ask-wait {
    border-color: rgba(211, 96, 47, 0.55);
    color: var(--wait-text);
    background: rgba(211, 96, 47, 0.14);
  }

  @media (min-width: 821px) {
    .topbar {
      order: -2;
      padding-left: max(calc(14px + var(--sa-l)), calc((100% - 880px) / 2 + 14px + var(--sa-l)));
      padding-right: max(calc(14px + var(--sa-r)), calc((100% - 880px) / 2 + 14px + var(--sa-r)));
    }

    .tabbar {
      order: -1;
      grid-template-columns: repeat(2, max-content);
      padding-top: 6px;
      padding-bottom: 6px;
      border-top: 0;
      border-bottom: 1px solid var(--border);
    }

    .tab[aria-current="page"] {
      box-shadow: inset 0 -2px 0 var(--accent);
    }

    .tabbar, .actionbar {
      padding-left: max(calc(12px + var(--sa-l)), calc((100% - 880px) / 2 + 12px + var(--sa-l)));
      padding-right: max(calc(12px + var(--sa-r)), calc((100% - 880px) / 2 + 12px + var(--sa-r)));
    }

    .app.wide .topbar,
    .app.wide .tabbar {
      padding-inline: max(24px, var(--sa-l)) max(24px, var(--sa-r));
    }

    .toast {
      width: min(856px, calc(100% - 24px));
      margin-inline: auto;
    }

    .stage.split {
      display: grid;
      grid-template-columns: clamp(340px, 32%, 460px) minmax(0, 1fr);
      grid-template-rows: minmax(0, 1fr);
      gap: 16px;
      padding: 12px max(24px, var(--sa-r)) max(16px, var(--sa-b)) max(24px, var(--sa-l));
    }

    .split > :global(.parcels) { padding: 0; }

    .split :global(.parcels .rows),
    .split .reader {
      border: 1px solid var(--border);
      border-radius: 12px;
      background: var(--surface);
    }

    .split .reader { overflow: hidden; }
    .split .reader-bar { padding: 6px 12px 6px 4px; background: transparent; }
    .split .actionbar { padding: 8px 12px 10px; justify-content: flex-end; background: transparent; }
    .split .action-btn { flex: 0 1 auto; padding-inline: 16px; }
  }

  @media (prefers-reduced-motion: reduce) {
    .icon-btn.spinning .spin-glyph { animation: none; }
    .tab, .action-btn { transition: none; }
  }
</style>
