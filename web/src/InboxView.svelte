<script lang="ts">
  import { onMount, tick } from "svelte";
  import { fade } from "svelte/transition";
  import {
    defaultCountdown,
    formatDuration,
    type InboxFilter,
    type InboxItem,
    type InboxResponse,
    type InboxScope,
    type InboxSection,
    inboxHookEventSummary,
    inboxSourceDisplayName,
    inboxTopicOf,
    isExternalInboxItem,
    summarizeHookSources,
    type Translate,
    topicTrust,
  } from "./api";
  import InboxDetail from "./InboxDetail.svelte";
  import InboxSources from "./InboxSources.svelte";
  import { listKeys } from "./listKeys";
  import type { Issue } from "./state.svelte";

  interface Props {
    inbox?: InboxResponse;
    filtered: InboxItem[];
    counts: Record<InboxFilter, number>;
    filter: InboxFilter;
    inboxScope: InboxScope;
    selectedKey: string;
    selectedItem?: InboxItem;
    sourcesOpen: boolean;
    wide: boolean;
    loading: boolean;
    issue?: Issue;
    askStale: boolean;
    updatedLabel: string;
    now: number;
    lang: string;
    openingAsk: boolean;
    openingCardID: string;
    scrollTop: number;
    focusKey: string;
    returnFocusSourcesBtn: boolean;
    fadeDuration: number;
    tr: Translate;
    onWideChange: (wide: boolean) => void;
    onScrollChange: (top: number) => void;
    onFocusRestored: () => void;
    onSourcesFocusRestored: () => void;
    selectFilter: (filter: InboxFilter) => void;
    selectScope: (scope: InboxScope) => void;
    selectItem: (key: string) => void;
    closeItem: () => void;
    openSources: () => void;
    closeSources: () => void;
    onRefresh: () => void;
    openAskFor: (beadID: string, cardID: string) => void;
  }

  let {
    inbox,
    filtered,
    counts,
    filter,
    inboxScope,
    selectedKey,
    selectedItem,
    sourcesOpen,
    wide,
    loading,
    issue,
    askStale,
    updatedLabel,
    now,
    lang,
    openingAsk,
    openingCardID,
    scrollTop,
    focusKey,
    returnFocusSourcesBtn,
    fadeDuration,
    tr,
    onWideChange,
    onScrollChange,
    onFocusRestored,
    onSourcesFocusRestored,
    selectFilter,
    selectScope,
    selectItem,
    closeItem,
    openSources,
    closeSources,
    onRefresh,
    openAskFor,
  }: Props = $props();

  const filters: InboxFilter[] = ["all", "internal", "external"];
  const scopes: InboxScope[] = ["mine", "crew"];
  let feedEl = $state<HTMLElement>();
  let sourcesBtnEl = $state<HTMLButtonElement>();

  onMount(() => {
    const mq = window.matchMedia("(min-width: 821px)");
    onWideChange(mq.matches);
    const onChange = (e: MediaQueryListEvent) => onWideChange(e.matches);
    mq.addEventListener("change", onChange);
    return () => mq.removeEventListener("change", onChange);
  });

  $effect(() => {
    if ((!selectedKey || wide) && feedEl) {
      const targetScroll = scrollTop;
      const targetFocus = !selectedKey ? focusKey : "";
      void tick().then(() => {
        if (feedEl) feedEl.scrollTop = targetScroll;
        if (targetFocus && feedEl) {
          const buttons = feedEl.querySelectorAll<HTMLButtonElement>("button[data-inbox-key]");
          for (const btn of buttons) {
            if (btn.dataset.inboxKey === targetFocus) {
              btn.focus({ preventScroll: true });
              btn.scrollIntoView({ block: "nearest" });
              onFocusRestored();
              return;
            }
          }
          feedEl.focus({ preventScroll: true });
          onFocusRestored();
        }
      });
    }
  });

  $effect(() => {
    if (!sourcesOpen && returnFocusSourcesBtn && sourcesBtnEl) {
      onSourcesFocusRestored();
      void tick().then(() => sourcesBtnEl?.focus({ preventScroll: true }));
    }
  });

  const expired = $derived(issue === "expired");
  const stale = $derived(issue === "offline");
  const showSide = $derived(wide || !selectedItem || expired);
  const showPanel = $derived(!expired && (wide || Boolean(selectedItem)));
  const sourceSummary = $derived(
    summarizeHookSources(
      inbox?.sources,
      inbox?.unavailable,
      inbox?.limited,
      stale || !inbox,
    ),
  );
  const sourceBarStatus = $derived.by(() => {
    const s = sourceSummary;
    if (s.blocked > 0 && s.refused > 0) {
      return {
        text: tr("mini.inbox_sources_blocked_refused", {
          blocked: s.blocked,
          refused: s.refused,
        }),
        fault: true,
      };
    }
    if (s.blocked > 0) {
      return {
        text: tr("mini.inbox_sources_blocked_count", { count: s.blocked }),
        fault: true,
      };
    }
    if (s.refused > 0) {
      return {
        text: tr("mini.inbox_sources_refused_count", { count: s.refused }),
        fault: true,
      };
    }
    if (s.partial) {
      return { text: tr("mini.inbox_sources_partial"), fault: false };
    }
    if (s.unknown > 0) {
      return { text: tr("mini.inbox_sources_unknown"), fault: false };
    }
    if (s.count === 0) {
      return { text: tr("mini.inbox_sources_empty_bar"), fault: false };
    }
    return { text: tr("mini.inbox_sources_accepted_bar"), fault: false };
  });
  function blocking(it: InboxItem) {
    return it.kind === "ask" && !isExternalInboxItem(it) && !it.default_at;
  }
  const blockingAsks = $derived(filtered.filter(blocking));
  const recentItems = $derived(filtered.filter((it) => !blocking(it)));

  function kindLabel(kind: string): string {
    switch (kind) {
      case "ask":
      case "mail":
      case "reply":
      case "timer":
      case "peer":
      case "mention":
      case "note":
      case "hook":
      case "topic":
        return tr(`mini.inbox_kind_${kind}`);
      default:
        return tr("mini.inbox_kind_note");
    }
  }

  function sectionNames(sections: InboxSection[]): string {
    return sections.map((sec) => tr(`mini.inbox_section_${sec}`)).join(", ");
  }

  function displayName(it: InboxItem): string {
    if (it.kind === "hook") return inboxSourceDisplayName(it.source ?? "", tr);
    if (it.kind === "mention") return tr("mini.inbox_kind_mention");
    if (it.kind === "note") return tr("mini.inbox_kind_note");
    if (it.kind === "timer") return tr("mini.inbox_kind_timer");
    if (it.sender) return it.sender;
    if (isExternalInboxItem(it)) return tr("mini.inbox_unknown_sender");
    return kindLabel(it.kind);
  }

  function rowSnippet(it: InboxItem): string {
    if (it.kind === "ask" || it.kind === "mention" || it.kind === "note") {
      if (it.title && it.excerpt && it.title !== it.excerpt) return `${it.title} · ${it.excerpt}`;
      return it.title || it.excerpt || (it.hidden ? tr("mini.inbox_hidden_content") : it.bead || "");
    }
    if (it.kind === "hook") {
      const title = it.thread?.title || it.title || "";
      const summary = inboxHookEventSummary(it, tr);
      if (
        title &&
        summary &&
        title.toLowerCase() !== summary.toLowerCase() &&
        !summary.toLowerCase().includes(title.toLowerCase())
      ) {
        return `${title} · ${summary}`;
      }
      return title || summary;
    }
    return it.excerpt || it.title || (it.hidden ? tr("mini.inbox_hidden_content") : "");
  }

  function ageLabel(iso: string, currentNow: number): string {
    const ms = Date.parse(iso);
    if (Number.isNaN(ms)) return "";
    const seconds = Math.max(0, Math.floor((currentNow - ms) / 1000));
    if (seconds < 60) return formatDuration(Math.max(1, seconds), tr);
    return formatDuration(seconds, tr);
  }

  function timeClock(iso: string, locale: string): string {
    const ms = Date.parse(iso);
    if (Number.isNaN(ms)) return "";
    try {
      return new Intl.DateTimeFormat(locale || "en", {
        hour: "2-digit",
        minute: "2-digit",
      }).format(new Date(ms));
    } catch {
      return "";
    }
  }

  function detailMeta(it: InboxItem): string {
    const route = it.to
      ? `${it.sender ?? ""} → ${it.to}`.trim()
      : "";
    const provenance =
      route ||
      it.source ||
      it.bead ||
      (it.reply_to ? tr("mini.inbox_reply_to_seq", { seq: it.reply_to }) : "");
    const count =
      it.kind === "hook"
        ? Math.max(it.thread?.count ?? 0, it.deliveries?.length ?? 0)
        : 0;
    const topic = inboxTopicOf(it);
    const countPart = topic
      ? tr(
          topic.clipped || topic.sent_unavailable
            ? "mini.inbox_topic_count_recent"
            : "mini.inbox_topic_count",
          { count: topic.messages.length },
        )
      : count > 0
        ? tr("mini.inbox_deliveries_count", { count })
        : "";
    return [timeClock(it.at, lang), provenance, countPart]
      .filter(Boolean)
      .join(" · ");
  }

  function pick(key: string) {
    if (feedEl) onScrollChange(feedEl.scrollTop);
    selectItem(key);
  }
</script>

<main class="inbox-shell" in:fade={{ duration: fadeDuration }}>
  {#if showSide}
    <section class="inbox-side reader-pane" aria-label={tr("mini.inbox_title")}>
      <header class="inbox-head">
        <div class="head-title">
          <h1 id="view-title">{tr("mini.inbox_title")}</h1>
          {#if !expired && !wide && updatedLabel}
            <div class="head-sub" aria-live="polite" role="status">{updatedLabel}</div>
          {/if}
        </div>
        {#if !expired}
          <fieldset class="filters scopes" aria-label={tr("mini.inbox_scope")}>
            {#each scopes as id (id)}
              <button
                type="button"
                aria-pressed={inboxScope === id}
                onclick={() => selectScope(id)}
              >
                <span>{tr(`mini.inbox_scope_${id}`)}</span>
              </button>
            {/each}
          </fieldset>
        {/if}
        {#if !wide && !expired}
          <div class="head-tools">
            <button
              type="button"
              class="icon-btn"
              class:spinning={loading}
              aria-label={tr("mini.refresh")}
              onclick={onRefresh}
            >
              <svg class="spin-glyph" viewBox="0 0 24 24" aria-hidden="true">
                <path d="M21 4v6h-6M3 20v-6h6" />
                <path d="M4 9a8.4 8.4 0 0 1 14-3l3 4M3 14l3 4a8.4 8.4 0 0 0 14-3" />
              </svg>
            </button>
          </div>
        {/if}
      </header>

      {#if expired}
        <div class="empty-state" role="status">
          <svg viewBox="0 0 24 24" aria-hidden="true">
            <rect x="4" y="10" width="16" height="11" rx="2" />
            <path d="M7 10V7a5 5 0 0 1 10 0v3m-5 5v2" />
          </svg>
          <h2>{tr("mini.inbox_expired_title")}</h2>
          <p>{tr("mini.inbox_expired_hint")}</p>
        </div>
      {:else}
        <fieldset class="filters" aria-label={tr("mini.inbox_title")}>
          {#each filters as id (id)}
            <button
              type="button"
              aria-pressed={filter === id}
              onclick={() => selectFilter(id)}
            >
              <span>{tr(`mini.inbox_filter_${id}`)}</span>
              <span class="num">{counts[id]}</span>
            </button>
          {/each}
        </fieldset>

        <!-- svelte-ignore a11y_no_noninteractive_element_interactions (delegated row navigation) -->
        <section class="feed" tabindex="-1" bind:this={feedEl} aria-label={tr("mini.inbox_title")} onkeydown={listKeys}>
          {#if inbox?.items.length && inbox.unavailable.length}
            <div class="partial-alert reader-notice" role="status">
              <span>{tr("mini.inbox_partial_banner", { sections: sectionNames(inbox.unavailable) })}</span>
              <button type="button" class="partial-retry ctl" onclick={onRefresh}>{tr("mini.retry")}</button>
            </div>
          {/if}

          {#if inbox?.limited?.length}
            <div class="limited-note reader-notice" role="status">
              {tr("mini.inbox_limited_banner", { sections: sectionNames(inbox.limited) })}
            </div>
          {/if}

          {#if !inbox && loading}
            <div class="empty-card" role="status">{tr("mini.loading")}</div>
          {:else if !inbox && stale}
            <div class="empty-state" role="status">
              <svg viewBox="0 0 24 24" aria-hidden="true">
                <path d="M2 13h6l2 3h4l2-3h6M3 11l3-7h12l4 9v7H2v-7l1-2Z" />
              </svg>
              <h2>{tr("mini.inbox_unavailable_title")}</h2>
              <p>{tr("mini.inbox_unavailable_hint")}</p>
              <button type="button" class="retry-btn ctl" onclick={onRefresh}>{tr("mini.retry")}</button>
            </div>
          {:else if inbox && inbox.items.length === 0 && inbox.unavailable.length > 0}
            <div class="empty-state" role="status">
              <svg viewBox="0 0 24 24" aria-hidden="true">
                <path d="M2 13h6l2 3h4l2-3h6M3 11l3-7h12l4 9v7H2v-7l1-2Z" />
              </svg>
              <h2>{tr("mini.inbox_unavailable_title")}</h2>
              <p>{tr("mini.inbox_partial_banner", { sections: sectionNames(inbox.unavailable) })}</p>
              <button type="button" class="retry-btn ctl" onclick={onRefresh}>{tr("mini.retry")}</button>
            </div>
          {:else if filtered.length === 0}
            <div class="empty-state" role="status">
              <svg viewBox="0 0 24 24" aria-hidden="true">
                <path d="M2 13h6l2 3h4l2-3h6M3 11l3-7h12l4 9v7H2v-7l1-2Z" />
              </svg>
              <h2>{tr("mini.inbox_empty_title")}</h2>
              <p>{tr("mini.inbox_empty_hint")}</p>
              {#if filter !== "all"}
                <button type="button" class="retry-btn ctl" onclick={() => selectFilter("all")}>
                  {tr("mini.inbox_filter_all")}
                </button>
              {:else}
                <button type="button" class="retry-btn ctl" onclick={onRefresh}>
                  {tr("mini.refresh")}
                </button>
              {/if}
            </div>
          {:else}
            {#each [blockingAsks, recentItems] as group, i}
              {#if group.length}
                <h2 class:wait={i === 0}>{tr(i === 0 ? "mini.inbox_needs_answer" : "mini.inbox_recent")}</h2>
                {#each group as it (it.key)}
                  {@const topic = inboxTopicOf(it)}
                  {@const external = isExternalInboxItem(it)}
                  {@const mapped = topic ? topicTrust(topic)?.as : it.as}
                  {@const countdown = it.kind === "ask" && it.default_at ? defaultCountdown(it.default_at, now, lang) : ""}
                  <button type="button" class="entry" class:pinned={i === 0}
                    data-row data-inbox-key={it.key}
                    aria-current={selectedKey === it.key ? "true" : undefined}
                    onclick={() => pick(it.key)}>
                    <span class="origin">
                      <span>{tr(external ? "mini.inbox_origin_external" : "mini.inbox_origin_internal")} · {kindLabel(it.kind)}</span>
                      <time datetime={it.at}>{ageLabel(it.at, now)}</time>
                    </span>
                    {#if external && it.kind !== "hook"}
                      <span class="trust"><bdi>{mapped ? tr("mini.inbox_topic_mapped_as", { user: mapped }) : tr("mini.inbox_untrusted_peer")}</bdi></span>
                    {/if}
                    <strong>
                      {#if topic}
                        <bdi>{topic.a}</bdi> ↔ <bdi>{topic.b}</bdi>
                      {:else}
                        <bdi>{displayName(it)}</bdi>
                      {/if}
                    </strong>
                    <span class="meta"><bdi>{detailMeta(it)}</bdi></span>
                    {#if countdown}<span class="meta">{tr("mini.inbox_default_in", { countdown })}</span>{/if}
                    <span class="snippet">
                      {#if topic && it.sender}<bdi>{it.sender}</bdi>{" · "}{/if}<bdi>{rowSnippet(it)}</bdi>
                    </span>
                    {#if it.answered_preview}
                      <span class="snippet">{tr("mini.inbox_in_reply_to")} · <bdi>{it.answered_preview}</bdi></span>
                    {/if}
                  </button>
                {/each}
              {/if}
            {/each}
          {/if}
        </section>

        {#if inboxScope === "mine" && inbox}
          <button
            type="button"
            class="sources-bar"
            bind:this={sourcesBtnEl}
            aria-haspopup="dialog"
            aria-expanded={sourcesOpen}
            onclick={() => {
              if (feedEl) onScrollChange(feedEl.scrollTop);
              openSources();
            }}
          >
            <span class="sources-label">
              <svg viewBox="0 0 24 24" aria-hidden="true">
                <path d="M3 12h4l2.5-6 4 12 2.5-6H21" />
              </svg>
              <span>{tr("mini.inbox_sources_title")}</span>
            </span>
            <span class="sources-status" class:fault={sourceBarStatus.fault}>
              <span>{sourceBarStatus.text}</span>
              <svg class="chev" viewBox="0 0 24 24" aria-hidden="true">
                <path d="m9 6 6 6-6 6" />
              </svg>
            </span>
          </button>
        {/if}
      {/if}
    </section>
  {/if}

  {#if showPanel}
    <InboxDetail
      item={selectedItem}
      sources={inbox?.sources ?? []}
      {wide}
      {now}
      {lang}
      stale={stale || askStale || !!inbox?.unavailable.includes("asks")}
      {expired}
      {openingAsk}
      {openingCardID}
      {tr}
      onBack={closeItem}
      {openAskFor}
    />
  {/if}

  {#if sourcesOpen && !expired}
    <InboxSources
      sources={inbox?.sources ?? []}
      partial={sourceSummary.partial}
      {lang}
      {tr}
      onClose={closeSources}
    />
  {/if}
</main>

<style>
  .inbox-shell, .inbox-side {
    display: flex;
    flex: 1;
    min-height: 0;
    min-width: 0;
  }

  .inbox-side {
    flex-direction: column;
    container-type: inline-size;
    overflow: hidden;
  }

  .inbox-head {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 6px;
    padding: calc(var(--sa-t) + 12px) 12px 8px 16px;
  }

  .head-title { flex: 1 0 8.5rem; }
  h1 { margin: 0; font-size: 1.625rem; line-height: 1.2; letter-spacing: -.025em; }
  .head-sub { font-size: .875rem; color: var(--secondary); }

  :where(button:not(.ctl)) {
    border: 0;
    background: transparent;
    font: inherit;
    color: inherit;
    cursor: pointer;
  }

  .icon-btn { display: grid; place-items: center; color: var(--secondary); }
  svg {
    width: 20px;
    height: 20px;
    flex: none;
    stroke: currentColor;
    stroke-width: 1.8;
    fill: none;
    stroke-linecap: round;
    stroke-linejoin: round;
  }

  @keyframes spin { to { transform: rotate(360deg); } }
  .spinning svg { animation: spin .8s linear infinite; }

  .filters {
    display: flex;
    flex: none;
    min-width: 0;
    margin: 0;
    padding: 0 8px;
    border: 0;
    border-bottom: 1px solid var(--border);
  }

  .filters button {
    flex: 1 1 auto;
    display: flex;
    align-items: center;
    justify-content: center;
    flex-wrap: wrap;
    gap: 2px 5px;
    padding: 6px 4px;
    font: 600 .9375rem/1.35 var(--sans);
    color: var(--secondary);
  }

  .filters button[aria-pressed="true"] {
    color: var(--accent);
    box-shadow: inset 0 -3px var(--accent);
  }

  .num { font-size: .875rem; font-variant-numeric: tabular-nums; }
  .scopes {
    padding: 3px;
    border: 0;
    border-radius: 12px;
    background: var(--inset);
    max-width: 100%;
  }

  .scopes button { padding-inline: 7px; }
  .scopes button[aria-pressed="true"] {
    background: var(--paper);
    border-radius: 9px;
    box-shadow: 0 1px 3px var(--border);
  }

  .feed {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
    padding-bottom: 12px;
  }

  .feed h2 { font-size: 1rem; margin: 16px 16px 0; }
  .entry {
    width: 100%;
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    gap: 3px;
    padding: 12px 16px 14px;
    text-align: start;
    border-bottom: 1px solid var(--border);
  }

  .entry:hover { background: var(--inset); }
  .entry[aria-current] { background: var(--selected); box-shadow: inset 4px 0 var(--accent); }
  .origin, .trust, .meta {
    color: var(--secondary);
    font-size: .9375rem;
    line-height: 1.4;
  }

  .origin { display: flex; justify-content: space-between; gap: 8px; font-weight: 600; }
  time { flex: none; font-weight: 450; font-variant-numeric: tabular-nums; }
  .trust { color: var(--wait-text); font-weight: 600; }
  strong { font-size: 1.125rem; line-height: 1.35; }
  .snippet {
    display: -webkit-box;
    -webkit-line-clamp: 2;
    line-clamp: 2;
    -webkit-box-orient: vertical;
    overflow: hidden;
  }

  .sources-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    flex: none;
    gap: 4px 10px;
    padding: 12px 16px;
    border-top: 1px solid var(--border);
    font-weight: 600;
    text-align: start;
  }

  .sources-label, .sources-status { display: flex; align-items: center; gap: 6px; }
  .sources-status { color: var(--secondary); font-size: .9375rem; margin-left: auto; }
  .fault { color: var(--fault-text); }
  .limited-note { border-left-color: var(--accent); }
  .empty-state, .empty-card { text-align: center; padding: 32px 16px; color: var(--secondary); }
  .empty-state h2 { color: var(--main); font-size: 1.25rem; }
  .empty-state svg { width: 36px; height: 36px; }

  @container (max-width: 23.5rem) {
    .scopes { order: 1; flex-basis: 100%; }
  }

  .feed:focus-visible, .entry:focus-visible, .sources-bar:focus-visible { outline-offset: -3px; }

  .wait, .pinned .origin { color: var(--wait-text); }

  @media (min-width: 821px) {
    .inbox-shell { gap: 16px; padding: 16px 24px; }
    .inbox-side:not(:only-child) { flex: 0 0 clamp(340px, 39%, 500px); }
    .inbox-head { padding: 12px 16px; }
  }
</style>
