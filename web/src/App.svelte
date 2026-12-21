<script lang="ts">
  import { onMount, tick } from "svelte";
  import { fade } from "svelte/transition";
  import InboxView from "./InboxView.svelte";
  import KeyHelp from "./KeyHelp.svelte";
  import LinesView from "./LinesView.svelte";
  import { escapeBack } from "./listKeys";
  import { keyboardInset } from "./media";
  import ParcelDetail from "./ParcelDetail.svelte";
  import ParcelList from "./ParcelList.svelte";
  import StatusBanner from "./StatusBanner.svelte";
  import { MiniState } from "./state.svelte";
  import { backButton, expandForPlatform, haptic, syncViewportFill, watchTelegramTheme, webApp } from "./telegram";

  let { openTelegram, unavailable }: { openTelegram: string; unavailable: string } = $props();
  const s = new MiniState();
  const { tr } = s;
  const reduceMotion = matchMedia("(prefers-reduced-motion: reduce)");
  const viewFade = { duration: reduceMotion.matches ? 0 : 120 };
  let helpOpen = $state(false);
  let composingNote = $state(false);
  let keyboard = $state(0);
  $effect(() => {
    const viewport = window.visualViewport;
    if (!composingNote || !viewport) return;
    const update = () => { keyboard = keyboardInset(window.innerHeight, viewport); };
    update();
    viewport.addEventListener("resize", update);
    viewport.addEventListener("scroll", update);
    return () => {
      viewport.removeEventListener("resize", update);
      viewport.removeEventListener("scroll", update);
      keyboard = 0;
    };
  });
  let inboxBtnEl = $state<HTMLButtonElement>();
  // From 821 px a parcel opened from the queue reads beside it; below, the
  // reader replaces the queue. The same reader instance serves both.
  const wideQuery = matchMedia("(min-width: 821px)");
  let wide = $state(wideQuery.matches);
  const split = $derived(wide && s.tab === "parcels" && !s.inboxOpen && !!s.detailID);
  const showNav = $derived(wide || (!s.detailID && !(s.inboxOpen && s.inboxSelectedItem)));

  function nativeBack() {
    if (helpOpen) helpOpen = false;
    else s.goBack();
  }

  // A note draft never follows the reader to another parcel.
  $effect.pre(() => {
    void s.detailID;
    composingNote = false;
  });

  $effect(() => {
    if (helpOpen || s.detailID || s.inboxOpen || s.sortOpen || s.tab !== "parcels") backButton?.show();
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
    const stopViewport = syncViewportFill();
    const onWide = (e: MediaQueryListEvent) => { wide = e.matches; };
    wideQuery.addEventListener("change", onWide);
    backButton?.onClick(nativeBack);
    webApp?.ready();
    expandForPlatform(webApp);
    return () => {
      stop();
      stopTheme();
      stopViewport();
      wideQuery.removeEventListener("change", onWide);
      backButton?.offClick(nativeBack);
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
  <div class="app" style:max-height={keyboard ? `calc(100dvh - ${keyboard}px)` : undefined} class:phoneShell={!wide && !s.inboxOpen}>
    {#if !wide && s.destination === "lines" && !s.detailID}
      <header class="topbar">
        <h1>{tr("mini.lines")}</h1>
        {@render freshness()}
      </header>
    {/if}
    {#if s.issue && !s.detailID && (!s.inboxOpen || s.hasContent)}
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
            queueLabel={split ? s.queueLabel : wide ? "" : s.updatedLabel} refresh={wide ? undefined : refreshBtn} yardMeta={s.yardMeta} pending={s.homeLoading}
            selectFilter={s.selectFilter} selectSort={s.selectSort} openDetail={s.selectParcel}
            bind:selectedID={s.parcelSelectedID} bind:sortOpen={s.sortOpen}
            focusID={split ? "" : s.parcelFocusID} scrollTop={s.parcelScrollTop}
            onFocusRestored={() => { s.parcelFocusID = ""; }} onScrollChange={(top) => { s.parcelScrollTop = top; }}
            fadeDuration={viewFade.duration} error={!!s.homeIssue} onHelp={() => { helpOpen = true; }} />
        {/if}
        {#if s.detailID}
          {@const acts = s.actionsFor(s.detailID)}
          {@const closes = split && !s.detailStack.length}
          <section class="reader reader-region reader-pane" aria-label={s.detail?.title || s.detailID} in:fade={viewFade}>
            <header class="reader-bar pane-header">
              <button type="button" class="back-btn" onclick={() => { haptic?.selectionChanged(); s.goBack(); }}>
                <span aria-hidden="true">{closes ? "×" : "‹"}</span>
                <span class="back-label">{closes ? tr("mini.close_parcel") : s.backLabel}</span>
              </button>
              {#if !wide}{@render freshness()}{/if}
              {#if s.detail}
                <button type="button" class="note-trigger" disabled={s.writing || s.issue === "expired"}
                  aria-expanded={composingNote} onclick={() => { composingNote = !composingNote; }}>
                  {tr("mini.note_btn")}
                </button>
              {/if}
            </header>
            {#if s.issue}
              <StatusBanner issue={s.issue} cached={s.hasContent} {tr} retry={s.retry} />
            {/if}
            <div class="content reader-body">
              {#if s.detail}
                <!-- Another parcel is a new instance: no draft, confirmation, media or terminal carries over. -->
                {#key s.detail.id}
                  <ParcelDetail detail={s.detail} expired={s.issue === "expired"} {tr} loadMedia={s.api.media} loadScreen={s.api.screen} interruptSession={acts.interruptSession} now={s.now} lang={s.lang}
                    writeBead={acts.writeBead} addNote={acts.addNote} toggleHold={acts.toggleHold} cancelBead={acts.cancelBead}
                    writing={s.writing || s.issue === "expired"} openAsk={acts.openAsk} openingAsk={s.openingAsk || s.issue === "expired"} openingCardID={s.openingCardID}
                    openDetail={s.openDetail}
                    bind:mediaIndex={s.mediaIndex} bind:mediaCompare={s.mediaCompare} bind:mediaNoteOpen={s.mediaNoteOpen} bind:composingNote reduceMotion={reduceMotion.matches} onToggle={() => haptic?.selectionChanged()} />
                {/key}
              {:else if !s.detailIssue}
                <div class="empty-card" role="status">{tr("mini.loading")}</div>
              {/if}
            </div>
            {@render toastBar()}
            <div class="actionbar">
              <button type="button" class="action-btn" onclick={s.askYardmaster}>{tr("mini.ask_yardmaster")}</button>
              {#if s.firstAsk}
                {@const ask = s.firstAsk}
                <button type="button" class="action-btn ask-wait telegram-action" disabled={s.openingAsk || s.issue === "expired"} onclick={() => acts.openAsk(ask.card_id)}>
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

    {#if showNav}
      <nav class="tabbar" aria-label={tr("mini.title")}>
        <button type="button" class="tab" aria-current={s.destination === "parcels" ? "page" : undefined} onclick={() => s.selectTab("parcels")}>
          <svg viewBox="0 0 24 24" aria-hidden="true"><path d="m12 2 10 5.5v10L12 23 2 17.5v-10L12 2Zm0 21V13L2 7.5M12 13l10-5.5M7 5l10 5.5v4"/></svg>
          {tr("mini.parcels")}
        </button>
        <button type="button" class="tab" bind:this={inboxBtnEl} aria-current={s.destination === "inbox" ? "page" : undefined} onclick={s.openInbox}>
          <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M2 13h6l2 3h4l2-3h6M2 13l4-9h12l4 9v7H2Z"/></svg>
          {tr("mini.inbox_title")}
        </button>
        <button type="button" class="tab" aria-current={s.destination === "lines" ? "page" : undefined} onclick={() => s.selectTab("lines")}>
          <svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="6" cy="5" r="3"/><circle cx="6" cy="19" r="3"/><circle cx="18" cy="5" r="3"/><path d="M6 8v8M18 8q0 5-6 5t-6 3"/></svg>
          {tr("mini.lines")}
        </button>
        {#if wide}
          {@render freshness()}
          <button type="button" class="icon-btn" aria-label={tr("mini.keys_help")} onclick={() => { helpOpen = true; }}>
            <svg viewBox="0 0 24 24" aria-hidden="true"><rect x="2" y="5" width="20" height="14" rx="2"/><path d="M6 9h.1M10 9h.1M14 9h.1M18 9h.1M6 12h.1M10 12h.1M14 12h.1M18 12h.1M8 15h8"/></svg>
          </button>
        {/if}
      </nav>
    {/if}

    {#if helpOpen}
      <KeyHelp {tr} onclose={() => { helpOpen = false; }} />
    {/if}
  </div>
{/if}

{#snippet freshness()}
  <div class="freshness">
    {#if s.updatedLabel}<span>{s.updatedLabel}</span>{/if}
    {@render refreshBtn()}
  </div>
{/snippet}

{#snippet refreshBtn()}
  <button type="button" class="icon-btn" class:spinning={s.loading} disabled={s.issue === "expired"} aria-label={tr("mini.refresh")} onclick={s.retry}>
    <svg class="spin-glyph" viewBox="0 0 24 24" aria-hidden="true"><path d="M21 4v6h-6M20 10a8 8 0 1 0-2 8"/></svg>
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
    height: var(--app-height);
    padding-inline: var(--sa-l) var(--sa-r);
    background: var(--paper);
    overflow-wrap: anywhere;
  }
  .phoneShell { padding-top: var(--sa-t); }
  @media (max-width: 820px) {
    .app:not(.phoneShell) > :global(.banner) { margin-top: calc(8px + var(--sa-t)); }
  }
  .topbar, .actionbar, .tabbar, .freshness, .toast {
    display: flex;
    align-items: center;
    gap: 8px;
  }
  .topbar {
    justify-content: space-between;
    padding: 8px 16px;
    border-bottom: 1px solid var(--border);
  }
  h1 { font-size: 1.5rem; margin: 0; flex: none; }
  .freshness {
    min-width: 0;
    margin-left: auto;
    color: var(--secondary);
    font-size: .875rem;
    font-variant-numeric: tabular-nums;
    text-align: right;
  }
  button:where(:not(.telegram-action)) {
    border: 0;
    background: transparent;
    color: var(--secondary);
    border-radius: 10px;
    font: 600 .875rem/1.35 var(--sans);
    padding: 8px 12px;
    cursor: pointer;
  }
  .icon-btn, .tab, .back-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 8px;
  }
  svg {
    width: 20px;
    height: 20px;
    flex-shrink: 0;
    stroke: currentColor;
    stroke-width: 1.8;
    fill: none;
    stroke-linecap: round;
    stroke-linejoin: round;
  }
  .icon-btn { flex: none; }
  .back-btn { max-width: 45%; padding-inline: 0 8px; color: var(--accent); }
  .back-btn > :first-child { font-size: 1.5rem; line-height: 1; }
  @keyframes spin { to { transform: rotate(360deg); } }
  .spinning .spin-glyph { animation: spin .8s linear infinite; }

  .stage, .reader {
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
    overflow: hidden;
  }
  .reader-bar .freshness { flex: 1; justify-content: flex-end; }
  @media (max-width: 420px) {
    .reader-bar { flex-wrap: wrap; gap: 0 8px; padding-block: 4px; }
    .reader-bar .freshness { order: 1; flex: 1 0 100%; justify-content: space-between; }
    .reader-bar .back-btn { max-width: 55%; }
  }
  .note-trigger { color: var(--accent); background: var(--inset); }
  .note-trigger[aria-expanded="true"] { background: var(--selected); }
  .reader-body { width: 100%; max-width: calc(65ch + 48px); margin-inline: auto; padding: 16px; gap: 16px; }
  .reader-body > :global(*) { flex-shrink: 0; }
  .toast {
    justify-content: center;
    margin: 8px 16px;
    padding: 8px 12px;
    border-radius: 8px;
    background: var(--inset);
    border: 1px solid var(--border);
    font-size: .875rem;
  }
  .toast-with-action { justify-content: space-between; flex-wrap: wrap; }
  .toast-action { color: var(--accent); background: var(--paper); }
  button:disabled { cursor: default; }
  .tabbar, .actionbar {
    flex: none;
    border-top: 1px solid var(--border);
    background: var(--bar-bg);
    padding: 8px 16px calc(var(--sa-b) + 8px);
  }
  .tabbar {
    order: 2;
    display: grid;
    grid-template-columns: repeat(3, auto);
    gap: 4px;
    padding-inline: 4px;
    align-items: stretch;
  }
  .tab {
    flex-direction: column;
    gap: 4px;
    padding: 4px 2px;
    font-size: .8125rem;
  }
  button:enabled:where(:hover):not(.telegram-action) { background: var(--inset); }
  .tab[aria-current="page"] { background: var(--selected); color: var(--accent); }
  .actionbar { flex-wrap: wrap; align-items: stretch; }
  .action-btn { flex: 1 1 auto; }
  .action-btn:not(.telegram-action) { color: var(--secondary); padding-inline: 8px; }

  @media (min-width: 821px) {
    .app { background: var(--page); padding-bottom: var(--sa-b); }
    .tabbar {
      display: flex;
      align-items: center;
      order: -1;
      padding: calc(var(--sa-t) + 12px) 24px 12px;
      border-top: 0;
      border-bottom: 1px solid var(--border);
    }
    .tab { flex-direction: row; padding: 8px 16px; gap: 8px; font-size: 1rem; }
    .stage.split {
      display: grid;
      grid-template-columns: clamp(340px, 39%, 500px) minmax(0, 1fr);
      grid-template-rows: minmax(0, 1fr);
      gap: 16px;
      padding: 16px 24px;
    }
    .split > :global(.parcels) {
      border: 1px solid var(--border);
      border-radius: 16px;
      background: var(--paper);
    }
    .reader-bar { padding: 4px 24px; }
    .reader-body { padding: 24px; }
    .actionbar { padding: 12px 24px; justify-content: flex-end; }
    .action-btn { flex: 0 1 auto; padding-inline: 16px; font-size: 1rem; }
  }
  @media (prefers-reduced-motion: reduce) {
    .spinning .spin-glyph { animation: none; }
  }
</style>
