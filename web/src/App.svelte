<script lang="ts">
  import { onMount } from "svelte";
  import { fade } from "svelte/transition";
  import { type Bootstrap, type Detail, type Filter, type Home, type Move, miniAPI, RequestError, type SortMode, type Translate } from "./api";
  import LinesView from "./LinesView.svelte";
  import ParcelDetail from "./ParcelDetail.svelte";
  import ParcelList from "./ParcelList.svelte";
  import { backButton, haptic, matchTelegramChrome, webApp } from "./telegram";

  let { openTelegram, unavailable }: { openTelegram: string; unavailable: string } = $props();
  const initData = webApp?.initData ?? "";
  const { json: api, media: loadMedia, screen: loadScreen } = miniAPI(initData);
  const reduceMotion = matchMedia("(prefers-reduced-motion: reduce)");
  const viewFade = { duration: reduceMotion.matches ? 0 : 120 };

  let bootstrap = $state<Bootstrap>();
  let launchError = $state(false);
  let tab = $state<"parcels" | "lines">("parcels");
  let filter = $state<Filter>("in_transit");
  let sort = $state<SortMode>("attention");
  let home = $state<Home>();
  let homeError = $state(false);
  let detail = $state<Detail>();
  let detailID = $state("");
  let detailError = $state(false);
  let mediaIndex = $state<number>();
  let openingAsk = $state(false);
  let writing = $state(false);
  let now = $state(Date.now());
  let toast = $state("");
  let toastTimer: ReturnType<typeof setTimeout> | undefined;
  let homeRequest: AbortController | undefined;
  let detailRequest: AbortController | undefined;

  const tr: Translate = (key, vars) => {
    let text = bootstrap?.strings?.[key] || key;
    for (const [name, value] of Object.entries(vars ?? {})) {
      text = text.replaceAll(`{${name}}`, () => String(value));
    }
    return text;
  };

  const firstAsk = $derived(detail?.asks?.find((ask) => !ask.default_at && !ask.answered_at));
  const lang = $derived(bootstrap?.lang || "en");
  const eta = $derived(detail?.eta ? tr("mini.eta", { value: detail.eta }) : detail?.late);
  const yardMeta = $derived(home
    ? [home.yard || bootstrap?.yard, tr("mini.active_count", { count: home.counts?.in_transit ?? 0 })].filter(Boolean).join(" · ")
    : "");
  const title = $derived(tr(tab === "parcels" ? "mini.parcels" : "mini.lines"));
  const backLabel = $derived(tr(tab === "lines" ? "mini.back_lines" : "mini.back_parcels"));

  $effect(() => {
    if (detailID || tab !== "parcels") backButton?.show();
    else backButton?.hide();
  });

  onMount(() => {
    const launch = new AbortController();
    const clock = setInterval(() => { now = Date.now(); }, 1000);
    backButton?.onClick(goBack);
    matchTelegramChrome();
    webApp?.ready();
    webApp?.expand();
    if (initData) void start(launch.signal);
    return () => {
      launch.abort();
      homeRequest?.abort();
      detailRequest?.abort();
      clearTimeout(toastTimer);
      clearInterval(clock);
      backButton?.offClick(goBack);
      backButton?.hide();
    };
  });

  async function start(signal: AbortSignal) {
    try {
      const result = await api<Bootstrap>("/bootstrap", { signal });
      if (signal.aborted) return;
      if (result?.ok !== true) throw new Error("Invalid Mini App bootstrap");
      bootstrap = result;
      if (bootstrap.lang) document.documentElement.lang = bootstrap.lang;
      if (bootstrap.strings?.["mini.title"]) document.title = bootstrap.strings["mini.title"];
      await loadHome();
    } catch {
      if (!signal.aborted) launchError = true;
    }
  }

  function goBack() {
    if (mediaIndex !== undefined) {
      mediaIndex = undefined;
    } else if (detailID) {
      detailRequest?.abort();
      detailID = "";
      detail = undefined;
    } else {
      tab = "parcels";
    }
  }

  function selectTab(next: typeof tab) {
    if (tab === next) return;
    tab = next;
    haptic?.selectionChanged();
  }

  function selectFilter(next: Filter) {
    if (filter === next) return;
    filter = next;
    haptic?.selectionChanged();
  }

  function selectSort(next: SortMode) {
    if (sort === next) return;
    sort = next;
    haptic?.selectionChanged();
  }

  async function loadHome() {
    homeRequest?.abort();
    const request = new AbortController();
    homeRequest = request;
    try {
      const result = await api<Home>("/home", { signal: request.signal });
      if (request.signal.aborted) return;
      if (
        !result?.counts ||
        (result.parcels !== null && !Array.isArray(result.parcels)) ||
        (result.lines !== undefined && result.lines !== null && !Array.isArray(result.lines))
      ) {
        throw new Error("Invalid Mini App home response");
      }
      home = result;
      homeError = false;
    } catch {
      if (!request.signal.aborted) homeError = true;
    }
  }

  async function openDetail(id: string) {
    haptic?.selectionChanged();
    detailRequest?.abort();
    const request = new AbortController();
    detailRequest = request;
    mediaIndex = undefined;
    detailID = id;
    detail = undefined;
    detailError = false;
    try {
      const result = await api<Detail>(`/beads/${encodeURIComponent(id)}`, { signal: request.signal });
      if (request.signal.aborted) return;
      if (result?.id !== id) throw new Error("Invalid Mini App detail response");
      detail = result;
    } catch {
      if (!request.signal.aborted) detailError = true;
    }
  }

  function showToast(message: string) {
    toast = message;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => { toast = ""; }, 2600);
  }

  async function openAsk(cardID: string) {
    if (!detail || openingAsk) return;
    openingAsk = true;
    try {
      const result = await api<{ ok: boolean }>(`/beads/${encodeURIComponent(detail.id)}/open-ask`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ card_id: cardID }),
      });
      if (result?.ok !== true) throw new Error("Invalid open ask response");
      haptic?.notificationOccurred("success");
      webApp?.close();
    } catch {
      haptic?.notificationOccurred("error");
      showToast(tr("mini.open_ask_failed"));
    } finally {
      openingAsk = false;
    }
  }

  async function writeBead(move?: Move, note = "") {
    if (!detail?.revision || writing) return;
    const { id, revision } = detail;
    writing = true;
    try {
      const path = move ? "move" : "release";
      const result = await api<{ ok: boolean }>(`/beads/${encodeURIComponent(id)}/${path}`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          revision,
          outcome: move?.kind === "done" ? move.outcome : undefined,
          to: move?.kind === "advance" ? move.to : undefined,
          note: move ? note : undefined,
        }),
      });
      if (result?.ok !== true) throw new Error("Invalid bead action response");
      haptic?.notificationOccurred("success");
      void loadHome();
      if (detailID === id) await openDetail(id);
    } catch (err) {
      haptic?.notificationOccurred("error");
      if (err instanceof RequestError && err.status === 409) {
        showToast(tr("mini.stale_revision"));
        void loadHome();
        if (detailID === id) await openDetail(id);
      } else {
        showToast(tr("mini.action_failed"));
      }
    } finally {
      writing = false;
    }
  }

  async function askYardmaster() {
    const id = detailID;
    if (!id) return;
    haptic?.impactOccurred("light");
    const prefill = `${id} `;
    const username = bootstrap?.bot_username;
    if (username && webApp?.openTelegramLink) {
      webApp.openTelegramLink(`https://t.me/${encodeURIComponent(username)}?text=${encodeURIComponent(prefill)}`);
    } else if (navigator.clipboard?.writeText) {
      try {
        await navigator.clipboard.writeText(prefill);
        showToast(tr("mini.copied", { id }));
      } catch {
        showToast(id);
      }
    } else {
      showToast(id);
    }
  }
</script>

{#if !bootstrap}
  <div class="status" role="status">
    <span class="status-mark" aria-hidden="true"><span class="parcel-mark"></span></span>
    {#if launchError}
      <p>{unavailable}</p>
    {:else if !initData}
      <p>{openTelegram}</p>
    {/if}
  </div>
{:else}
  <div class="app">
    {#if detailID}
      <header class="topbar">
        <button type="button" class="back-btn" onclick={() => { haptic?.selectionChanged(); goBack(); }}>
          <span aria-hidden="true">‹</span>
          {backLabel}
        </button>
        {#if eta}<span class="eta-pill">{eta}</span>{/if}
      </header>
    {:else}
      <header class="topbar">
        <div class="topbar-title">
          <strong id="view-title">{title}</strong>
          <small>{yardMeta}</small>
        </div>
        <button type="button" class="icon-btn" aria-label={tr("mini.refresh")} onclick={() => { haptic?.impactOccurred("light"); void loadHome(); }}>↻</button>
      </header>
    {/if}

    <ParcelList {home} {now} {lang} {filter} {sort} {tr} {selectFilter} {selectSort} {openDetail}
      fadeDuration={viewFade.duration} error={homeError} hidden={!!detailID || tab !== "parcels"} />
    <LinesView {home} {tr} {openDetail}
      fadeDuration={viewFade.duration} error={homeError} hidden={!!detailID || tab !== "lines"} />
    {#if detailID}
      <main class="content" in:fade={viewFade}>
        {#if detailError}
          <div class="empty-card" role="status">{tr("mini.unavailable")}</div>
        {:else if detail}
          <ParcelDetail {detail} {tr} {loadMedia} {loadScreen} {now} {lang} {writeBead} {writing} {openAsk} {openingAsk}
            bind:mediaIndex reduceMotion={reduceMotion.matches} onToggle={() => haptic?.selectionChanged()} />
        {:else}
          <div class="empty-card" role="status">{tr("mini.loading")}</div>
        {/if}
      </main>
    {/if}

    {#if toast}
      <div class="toast" role="status">{toast}</div>
    {/if}

    {#if detailID}
      <div class="actionbar">
        {#if firstAsk}
          <button type="button" class="action-btn ask-wait" disabled={openingAsk} onclick={() => openAsk(firstAsk.card_id)}>{tr(openingAsk ? "mini.opening_ask" : "mini.open_ask")}</button>
        {/if}
        <button type="button" class="action-btn" onclick={askYardmaster}>{tr("mini.ask_yardmaster")}</button>
      </div>
    {:else}
      <nav class="tabbar" aria-labelledby="view-title">
        <button type="button" class="tab" aria-current={tab === "parcels" ? "page" : undefined} onclick={() => selectTab("parcels")}>
          <span class="parcel-mark" aria-hidden="true"></span>{tr("mini.parcels")}
        </button>
        <button type="button" class="tab" aria-current={tab === "lines" ? "page" : undefined} onclick={() => selectTab("lines")}>
          <span class="lines-mark" aria-hidden="true"></span>{tr("mini.lines")}
        </button>
      </nav>
    {/if}
  </div>
{/if}

<style>
  .status {
    display: grid;
    flex: 1;
    place-content: center;
    justify-items: center;
    gap: 14px;
    padding: 24px;
    color: var(--text-2);
    text-align: center;
  }

  .status p { margin: 0; font-size: 14px; }

  .status-mark {
    display: grid;
    width: 56px;
    height: 56px;
    place-items: center;
    border: 1px solid var(--border);
    border-radius: 16px;
    background: var(--surface);
  }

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

  /* Tab marks */
  .parcel-mark, .lines-mark {
    display: inline-block;
    position: relative;
    width: 15px;
    height: 15px;
    flex-shrink: 0;
  }

  .parcel-mark {
    border: 1.5px solid currentColor;
    border-radius: 3px;
  }

  .parcel-mark::after {
    position: absolute;
    top: 0;
    left: 50%;
    height: 6px;
    border-left: 1.5px solid currentColor;
    content: "";
  }

  .lines-mark::before, .lines-mark::after {
    position: absolute;
    top: 3px;
    left: 0;
    width: 11px;
    height: 1.8px;
    border-radius: 1px;
    background: currentColor;
    box-shadow: 0 4px currentColor, 0 8px currentColor;
    content: "";
  }

  .lines-mark::after {
    right: 0;
    left: auto;
    width: 2px;
  }
</style>
