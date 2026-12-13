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
    onBack: () => void;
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
    onBack,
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
    if ((!selectedItem || wide) && feedEl) {
      const targetScroll = scrollTop;
      const targetFocus = !selectedItem ? focusKey : "";
      void tick().then(() => {
        if (feedEl && targetScroll > 0) feedEl.scrollTop = targetScroll;
        if (targetFocus && feedEl) {
          const buttons = feedEl.querySelectorAll<HTMLButtonElement>("button[data-inbox-key]");
          for (const btn of buttons) {
            if (btn.dataset.inboxKey === targetFocus) {
              btn.focus({ preventScroll: true });
              break;
            }
          }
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
  const blockingAsks = $derived(
    filtered.filter((it) => it.kind === "ask" && !it.default_at),
  );
  const recentItems = $derived(
    filtered.filter((it) => !(it.kind === "ask" && !it.default_at)),
  );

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
      : count > 1
        ? tr("mini.inbox_deliveries_count", { count })
        : "";
    return [timeClock(it.at, lang), kindLabel(it.kind), provenance, countPart]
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
    <section class="inbox-side" aria-label={tr("mini.inbox_title")}>
      <header class="inbox-head">
        <button
          type="button"
          class="icon-btn"
          aria-label={tr("mini.back_parcels")}
          onclick={onBack}
        >
          <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M15 5l-7 7 7 7" /></svg>
        </button>
        <div class="head-title">
          <h1 id="view-title">{tr("mini.inbox_title")}</h1>
          {#if expired}
            <div class="head-sub">{tr("mini.inbox_expired_title")}</div>
          {:else if updatedLabel}
            <div class="head-sub" aria-live="polite" role="status">{updatedLabel}</div>
          {/if}
        </div>
        {#if !expired}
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

        <section class="feed" bind:this={feedEl} aria-label={tr("mini.inbox_title")} onkeydown={listKeys}>
          {#if inbox?.unavailable?.length}
            <div class="partial-alert" role="status">
              <span>{tr("mini.inbox_partial_banner", { sections: sectionNames(inbox.unavailable) })}</span>
              <button type="button" class="partial-retry" onclick={onRefresh}>{tr("mini.retry")}</button>
            </div>
          {/if}

          {#if inbox?.limited?.length}
            <div class="limited-note" role="status">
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
              <button type="button" class="retry-btn" onclick={onRefresh}>{tr("mini.retry")}</button>
            </div>
          {:else if inbox && inbox.items.length === 0 && inbox.unavailable.length > 0}
            <div class="empty-state" role="status">
              <svg viewBox="0 0 24 24" aria-hidden="true">
                <path d="M2 13h6l2 3h4l2-3h6M3 11l3-7h12l4 9v7H2v-7l1-2Z" />
              </svg>
              <h2>{tr("mini.inbox_unavailable_title")}</h2>
              <p>{tr("mini.inbox_partial_banner", { sections: sectionNames(inbox.unavailable) })}</p>
              <button type="button" class="retry-btn" onclick={onRefresh}>{tr("mini.retry")}</button>
            </div>
          {:else if filtered.length === 0}
            <div class="empty-state" role="status">
              <svg viewBox="0 0 24 24" aria-hidden="true">
                <path d="M2 13h6l2 3h4l2-3h6M3 11l3-7h12l4 9v7H2v-7l1-2Z" />
              </svg>
              <h2>{tr("mini.inbox_empty_title")}</h2>
              <p>{tr("mini.inbox_empty_hint")}</p>
              {#if filter !== "all"}
                <button type="button" class="retry-btn" onclick={() => selectFilter("all")}>
                  {tr("mini.inbox_filter_all")}
                </button>
              {:else}
                <button type="button" class="retry-btn" onclick={onRefresh}>
                  {tr("mini.refresh")}
                </button>
              {/if}
            </div>
          {:else}
            {#if blockingAsks.length > 0}
              <h2 class="section-label wait">
                <i class="wait-dot" aria-hidden="true"></i>
                {tr("mini.inbox_needs_answer")}
              </h2>
              {#each blockingAsks as it (it.key)}
                <button
                  type="button"
                  class="entry pinned"
                  class:selected={selectedKey === it.key}
                  data-row
                  data-inbox-key={it.key}
                  aria-current={selectedKey === it.key ? "true" : undefined}
                  onclick={() => pick(it.key)}
                >
                  <span class="stamp ask" aria-hidden="true">
                    <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M7 3h10a5 5 0 0 1 5 5v6a5 5 0 0 1-5 5H9l-5 3v-4a5 5 0 0 1-2-4V8a5 5 0 0 1 5-5Z" /><path d="M9.6 9a2.5 2.5 0 1 1 4 1.7c-1 .6-1.6 1-1.6 2M12 15.5v.1" /></svg>
                  </span>
                  <span class="grow">
                    <span class="id-row">
                      <bdi class="name">{displayName(it)}</bdi>
                      <span class="tag ask">{tr("mini.inbox_kind_ask")}</span>
                      <time>{ageLabel(it.at, now)}</time>
                    </span>
                    <span class="snippet"><bdi>{rowSnippet(it)}</bdi></span>
                    <span class="meta"><bdi>{detailMeta(it)}</bdi></span>
                  </span>
                </button>
              {/each}
            {/if}

            {#if recentItems.length > 0}
              <h2 class="section-label">
                <span>{tr("mini.inbox_recent")}</span>
                <span class="line" aria-hidden="true"></span>
              </h2>
              {#each recentItems as it (it.key)}
                {@const external = isExternalInboxItem(it)}
                {@const isPeer = it.kind === "peer" || (external && it.kind !== "hook")}
                {@const isHook = it.kind === "hook"}
                {@const countdown = it.kind === "ask" && it.default_at ? defaultCountdown(it.default_at, now, lang) : ""}
                {@const topic = inboxTopicOf(it)}
                {@const trust = topic ? topicTrust(topic) : { as: it.as }}
                <button
                  type="button"
                  class="entry"
                  class:selected={selectedKey === it.key}
                  data-row
                  data-inbox-key={it.key}
                  aria-current={selectedKey === it.key ? "true" : undefined}
                  onclick={() => pick(it.key)}
                >
                  <span class="stamp" class:peer={isPeer} class:hook={isHook} aria-hidden="true">
                    {#if it.kind === "ask"}
                      <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M7 3h10a5 5 0 0 1 5 5v6a5 5 0 0 1-5 5H9l-5 3v-4a5 5 0 0 1-2-4V8a5 5 0 0 1 5-5Z" /><path d="M9.6 9a2.5 2.5 0 1 1 4 1.7c-1 .6-1.6 1-1.6 2M12 15.5v.1" /></svg>
                    {:else if isPeer}
                      <svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="9.6" /><ellipse cx="12" cy="12" rx="4.5" ry="9.6" /><path d="M2.4 12h19.2M4 6.7q8 3 16 0M4 17.3q8-3 16 0" /></svg>
                    {:else if isHook}
                      {#if it.source === "gh-webhook"}
                        <svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="9.2" /><path d="m8.6 12.2 2.3 2.3 4.6-4.8" /></svg>
                      {:else if it.source === "homelab-alerts"}
                        <svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="4" width="18" height="6.5" rx="2" /><rect x="3" y="13.5" width="18" height="6.5" rx="2" /><path d="M7 7.25h.01M7 16.75h.01M11 7.25h6M11 16.75h6" /></svg>
                      {:else}
                        <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M6 18V7a4 4 0 0 1 4-4h4m-4 10a4 4 0 0 1 4-4h3m-7 4a4 4 0 0 1-4 4" /><circle cx="17" cy="3.5" r="2.3" /><circle cx="19" cy="9" r="2.3" /><circle cx="6" cy="20" r="2.3" /></svg>
                      {/if}
                    {:else if it.kind === "mention"}
                      <svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="4" /><path d="M16 8v5a3 3 0 0 0 6 0v-1a10 10 0 1 0-4.5 8.3" /></svg>
                    {:else if it.kind === "timer"}
                      <svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="13.4" r="8.2" /><path d="M10 2h4m-2 3V2m6 5 2-2m-8 4v5l3 2" /></svg>
                    {:else if it.kind === "note"}
                      <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M5 10a7 7 0 0 1 14 0v4l2 3H3l2-3ZM9 20q3 3 6 0" /></svg>
                    {:else}
                      <svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="5" width="18" height="14" rx="2.5" /><path d="m4 7 8 6 8-6" /></svg>
                    {/if}
                  </span>
                  <span class="grow">
                    <span class="id-row">
                      {#if topic}
                        <span class="name pair">
                          <bdi class="pair-part">{topic.a}</bdi>
                          <svg class="pair-arrow" viewBox="0 0 24 24" aria-hidden="true"><path d="M7 8 3 12l4 4M17 8l4 4-4 4M3 12h18" /></svg>
                          <bdi class="pair-part">{topic.b}</bdi>
                        </span>
                      {:else}
                        <bdi class="name">{displayName(it)}</bdi>
                      {/if}
                      {#if external}
                        <span class="tag" class:peer={isPeer}>
                          <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M5 19 19 5M6 5h13v13" /></svg>
                          {tr("mini.inbox_origin_external")}
                        </span>
                      {:else if it.kind === "ask" && it.default_at}
                        <span class="tag quiet">{countdown || tr("mini.will_default")}</span>
                      {:else if it.kind === "reply" || it.reply_to}
                        <span class="tag">{tr("mini.inbox_kind_reply")}</span>
                      {/if}
                      <time>{ageLabel(it.at, now)}</time>
                    </span>

                    {#if isPeer && trust}
                      <span class="trust">
                        {#if trust.as}
                          <svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="9.6" /><ellipse cx="12" cy="12" rx="4.5" ry="9.6" /><path d="M2.4 12h19.2M4 6.7q8 3 16 0M4 17.3q8-3 16 0" /></svg>
                          <bdi>{topic ? tr("mini.inbox_topic_mapped_as", { user: trust.as }) : tr("mini.inbox_as_user", { user: trust.as })}</bdi>
                        {:else}
                          <svg viewBox="0 0 24 24" aria-hidden="true"><path d="m12 2 8 3v6c0 5-3.5 8-8 11-4.5-3-8-6-8-11V5ZM12 7v5m0 3v.1" /></svg>
                          <span>{tr("mini.inbox_untrusted_peer")}</span>
                        {/if}
                      </span>
                    {/if}

                    {#if rowSnippet(it)}
                      <span class="snippet">
                        {#if topic && it.sender}<b class="by"><bdi>{it.sender}</bdi></b>{" · "}{/if}<bdi>{rowSnippet(it)}</bdi>
                      </span>
                    {/if}

                    {#if it.answered_preview}
                      <span class="quote">
                        <svg viewBox="0 0 24 24" aria-hidden="true"><path d="m10 5-7 7 7 7m-7-7h10a8 8 0 0 1 8 8" /></svg>
                        <bdi>{it.answered_preview}</bdi>
                      </span>
                    {/if}

                    <span class="meta"><bdi>{detailMeta(it)}</bdi></span>
                  </span>
                </button>
              {/each}
            {/if}
          {/if}
        </section>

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
            {#if sourceBarStatus.fault}
              <i class="fault-dot" aria-hidden="true"></i>
            {/if}
            <span>{sourceBarStatus.text}</span>
            <svg class="chev" viewBox="0 0 24 24" aria-hidden="true">
              <path d="m9 6 6 6-6 6" />
            </svg>
          </span>
        </button>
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
      stale={stale || askStale}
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
  .inbox-shell {
    display: flex;
    flex: 1;
    min-width: 0;
    min-height: 0;
    background: var(--bg);
  }

  .inbox-side {
    display: flex;
    flex: 1;
    flex-direction: column;
    min-width: 0;
    min-height: 0;
    background: var(--bg);
  }

  .inbox-head {
    display: flex;
    align-items: center;
    gap: 6px;
    padding: calc(var(--sa-t) + 8px) 10px 8px 6px;
    min-height: 60px;
    border-bottom: 1px solid var(--border-dim);
    flex-shrink: 0;
  }

  .head-title {
    flex: 1;
    min-width: 0;
  }

  .head-title h1 {
    margin: 0;
    font-size: 20px;
    font-weight: 700;
    letter-spacing: -0.025em;
    line-height: 1.2;
  }

  .head-sub {
    margin-top: 2px;
    font-size: 11.5px;
    color: var(--muted);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .head-tools {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    flex-shrink: 0;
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
    width: 21px;
    height: 21px;
    stroke: currentColor;
    stroke-width: 1.85;
    fill: none;
    stroke-linecap: round;
    stroke-linejoin: round;
  }

  @keyframes spin {
    to { transform: rotate(360deg); }
  }

  .icon-btn.spinning .spin-glyph {
    animation: spin 0.8s linear infinite;
  }

  .filters {
    display: flex;
    align-items: center;
    gap: 2px;
    padding: 3px;
    margin: 10px 12px 0;
    border: 0;
    border-radius: 12px;
    background: var(--surface);
    flex-shrink: 0;
  }

  .filters button {
    flex: 1;
    min-width: 44px;
    min-height: 44px;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 5px;
    padding: 5px 6px;
    border: 0;
    border-radius: 9px;
    background: transparent;
    color: var(--muted);
    font: 560 13px var(--sans);
    white-space: nowrap;
    cursor: pointer;
  }

  .filters:not(.scopes) button:first-child {
    flex: 0.72;
  }

  .filters button[aria-pressed="true"] {
    background: var(--text);
    color: var(--bg);
    font-weight: 650;
  }

  .filters .num {
    font-size: 11px;
    font-variant-numeric: tabular-nums;
    opacity: 0.88;
  }

  .feed {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
    padding: 0 10px 14px;
  }

  .sources-bar {
    width: 100%;
    min-height: 50px;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    padding: 10px 14px calc(10px + var(--sa-b));
    border: 0;
    border-top: 1px solid var(--border);
    background: var(--bg);
    color: var(--text);
    font: 620 14px var(--sans);
    cursor: pointer;
    flex-shrink: 0;
  }

  .sources-label {
    display: inline-flex;
    align-items: center;
    gap: 9px;
    min-width: 0;
    white-space: nowrap;
  }

  .sources-label svg {
    width: 18px;
    height: 18px;
    stroke: currentColor;
    stroke-width: 1.9;
    fill: none;
    stroke-linecap: round;
    stroke-linejoin: round;
    flex-shrink: 0;
  }

  .sources-status {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    font-size: 13px;
    font-weight: 560;
    color: var(--muted);
    min-width: 0;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .sources-status.fault {
    color: var(--fault-text);
  }

  .fault-dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: var(--fault);
    display: inline-block;
    flex-shrink: 0;
  }

  .sources-status .chev {
    width: 16px;
    height: 16px;
    stroke: currentColor;
    stroke-width: 1.9;
    fill: none;
    stroke-linecap: round;
    stroke-linejoin: round;
    flex-shrink: 0;
    color: var(--muted);
  }

  .partial-alert {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    margin: 12px 2px 4px;
    padding: 10px 12px;
    border-radius: 11px;
    background: var(--wait-tint);
    border: 1px solid var(--wait-border);
    color: var(--wait-text);
    font-size: 12.5px;
    line-height: 1.4;
  }

  .partial-retry {
    min-height: 44px;
    padding: 0 12px;
    border: 1px solid var(--wait-border);
    border-radius: 9px;
    background: var(--bg);
    color: var(--text);
    font: 620 12.5px var(--sans);
    cursor: pointer;
    flex-shrink: 0;
  }

  .limited-note {
    margin: 10px 2px 2px;
    padding: 8px 11px;
    border-radius: 9px;
    background: var(--surface);
    border: 1px solid var(--border-dim);
    color: var(--muted);
    font-size: 12px;
    line-height: 1.4;
  }

  .section-label {
    display: flex;
    align-items: center;
    gap: 8px;
    margin: 16px 6px 6px;
    font-size: 12.5px;
    font-weight: 630;
    color: var(--muted);
  }

  .section-label.wait {
    color: var(--wait-text);
    margin: 14px 6px 8px;
  }

  .section-label .line {
    flex: 1;
    height: 1px;
    background: var(--border-dim);
  }

  .wait-dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: var(--wait);
    display: inline-block;
    flex-shrink: 0;
  }

  .entry {
    width: 100%;
    min-height: 44px;
    text-align: left;
    display: flex;
    align-items: flex-start;
    gap: 11px;
    padding: 12px 7px;
    border: 0;
    border-radius: 12px;
    background: transparent;
    color: inherit;
    font: inherit;
    position: relative;
    cursor: pointer;
  }

  .entry + .entry::before {
    content: "";
    position: absolute;
    top: 0;
    left: 56px;
    right: 6px;
    height: 1px;
    background: var(--border-dim);
  }

  .entry.selected {
    background: var(--surface-active);
  }

  .entry.selected::before,
  .entry.selected + .entry::before {
    display: none;
  }

  .entry.pinned {
    background: var(--wait-tint);
    border: 1px solid var(--wait-border);
    padding: 12px 10px;
    align-items: center;
    margin: 0 2px 6px;
    width: calc(100% - 4px);
  }

  .entry.pinned + .entry.pinned::before {
    display: none;
  }

  .entry.pinned.selected {
    box-shadow: inset 0 0 0 1px var(--wait);
  }

  .stamp {
    width: 38px;
    height: 38px;
    border-radius: 50%;
    background: var(--surface-2);
    color: var(--text-2);
    display: grid;
    place-items: center;
    flex-shrink: 0;
    margin-top: 1px;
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

  .stamp.peer,
  .stamp.hook {
    border-radius: 11px;
    background: var(--surface);
    border: 1px solid var(--border);
    color: var(--text);
  }

  .stamp.ask {
    border-radius: 11px;
    background: var(--wait-surface);
    color: var(--wait-text);
  }

  .grow {
    flex: 1;
    min-width: 0;
  }

  .id-row {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 5px 6px;
    min-width: 0;
  }

  .name {
    font-size: 15px;
    font-weight: 660;
    line-height: 1.35;
    color: var(--text);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    max-width: 100%;
    unicode-bidi: isolate;
  }

  .name.pair {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    min-width: 0;
  }

  .pair-part {
    overflow: hidden;
    text-overflow: ellipsis;
    min-width: 0;
  }

  .pair-arrow {
    width: 16px;
    height: 16px;
    flex-shrink: 0;
    stroke: var(--muted);
    stroke-width: 1.8;
    fill: none;
    stroke-linecap: round;
    stroke-linejoin: round;
  }

  .by {
    font-weight: 620;
    color: var(--text);
  }

  .id-row time {
    margin-left: auto;
    font-size: 11.5px;
    color: var(--muted);
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
    flex-shrink: 0;
  }

  .tag {
    display: inline-flex;
    align-items: center;
    gap: 3px;
    font-size: 11px;
    line-height: 1.48;
    font-weight: 580;
    padding: 0 5px;
    border-radius: 5px;
    border: 1px solid var(--border-strong);
    color: var(--muted);
    white-space: nowrap;
    flex-shrink: 0;
  }

  .tag svg {
    width: 11px;
    height: 11px;
    stroke: currentColor;
    stroke-width: 2;
    fill: none;
    stroke-linecap: round;
    stroke-linejoin: round;
  }

  .tag.peer {
    background: var(--surface);
    color: var(--text-2);
  }

  .tag.ask {
    background: var(--wait-surface);
    border-color: transparent;
    color: var(--wait-text);
  }

  .tag.quiet {
    border-style: dashed;
    background: var(--surface-2);
    color: var(--text-2);
  }

  .trust {
    display: flex;
    align-items: center;
    gap: 5px;
    margin-top: 3px;
    font-size: 12px;
    font-weight: 560;
    color: var(--muted);
    overflow-wrap: anywhere;
  }

  .trust svg {
    width: 14px;
    height: 14px;
    stroke: currentColor;
    stroke-width: 1.9;
    fill: none;
    flex-shrink: 0;
  }

  .snippet {
    display: block;
    margin-top: 3px;
    color: var(--text-2);
    font-size: 14px;
    line-height: 1.4;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .quote {
    display: flex;
    align-items: center;
    gap: 5px;
    margin-top: 4px;
    font-size: 12px;
    color: var(--muted);
    min-width: 0;
  }

  .quote svg {
    width: 14px;
    height: 14px;
    stroke: currentColor;
    stroke-width: 1.8;
    fill: none;
    flex-shrink: 0;
  }

  .quote bdi {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    min-width: 0;
  }

  .meta {
    display: block;
    margin-top: 5px;
    font: 11px/1.45 var(--mono);
    color: var(--muted);
    overflow-wrap: anywhere;
  }

  .empty-state {
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 8px;
    text-align: center;
    color: var(--muted);
    min-height: 280px;
    margin: 0 auto;
    padding: 28px 18px;
    max-width: 320px;
  }

  .empty-state svg {
    width: 32px;
    height: 32px;
    stroke: currentColor;
    stroke-width: 1.7;
    fill: none;
  }

  .empty-state h2 {
    margin: 0;
    font-size: 17px;
    color: var(--text);
  }

  .empty-state p {
    margin: 0;
    font-size: 13px;
    line-height: 1.45;
  }

  .retry-btn {
    margin-top: 6px;
    min-height: 44px;
    padding: 8px 18px;
    border: 1px solid var(--border);
    border-radius: 10px;
    background: var(--surface);
    color: var(--text);
    font: 600 13.5px var(--sans);
    cursor: pointer;
  }

  @media (min-width: 821px) {
    .inbox-side {
      flex: 0 0 clamp(360px, 39%, 468px);
      border-right: 1px solid var(--border);
    }

    .inbox-head {
      min-height: 70px;
      padding-inline: 12px 16px;
    }

    .filters {
      margin: 14px 16px 0;
    }

    .feed {
      padding-inline: 14px;
    }
  }

  @media (max-width: 355px) {
    .filters {
      margin-inline: 8px;
    }

    .filters button {
      font-size: 12px;
      padding-inline: 4px;
      gap: 3px;
    }

    .entry {
      gap: 8px;
      padding-inline: 5px;
    }

    .stamp {
      width: 34px;
      height: 34px;
    }

    .name {
      font-size: 14px;
    }

    .sources-bar {
      padding-inline: 10px;
      font-size: 13px;
      gap: 6px;
    }

    .sources-status {
      font-size: 12px;
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .icon-btn.spinning .spin-glyph {
      animation: none;
    }
  }
</style>
