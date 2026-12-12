<script lang="ts">
  import {
    defaultCountdown,
    type InboxDelivery,
    type InboxHookSource,
    type InboxItem,
    type InboxMode,
    inboxAlertStateLabel,
    inboxCheckStateLabel,
    inboxSourceDisplayName,
    isEligibleLocalAsk,
    isExternalInboxItem,
    normalizeHookStatus,
    type Translate,
  } from "./api";

  interface Props {
    item?: InboxItem;
    sources?: InboxHookSource[];
    mode: InboxMode;
    wide: boolean;
    now: number;
    lang: string;
    stale: boolean;
    expired: boolean;
    openingAsk: boolean;
    openingCardID: string;
    tr: Translate;
    selectMode: (mode: InboxMode) => void;
    onBack: () => void;
    openAskFor: (beadID: string, cardID: string) => void;
  }

  let {
    item,
    sources = [],
    mode,
    wide,
    now,
    lang,
    stale,
    expired,
    openingAsk,
    openingCardID,
    tr,
    selectMode,
    onBack,
    openAskFor,
  }: Props = $props();

  let readingEl = $state<HTMLDivElement>();

  $effect(() => {
    if (item?.key && !wide && readingEl) {
      readingEl.scrollTop = 0;
      readingEl.focus({ preventScroll: true });
    }
  });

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
        return tr(`mini.inbox_kind_${kind}`);
      default:
        return tr("mini.inbox_kind_note");
    }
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

  function reviewStateLabel(state?: string): string {
    switch (state) {
      case "approved":
      case "changes_requested":
      case "commented":
      case "reviewed":
        return tr(`mini.inbox_event_review_${state}`);
      default:
        return tr("mini.inbox_event_review_reviewed");
    }
  }

  function commentStateLabel(state?: string): string {
    switch (state) {
      case "edited":
      case "deleted":
        return tr(`mini.inbox_event_comment_${state}`);
      default:
        return tr("mini.inbox_event_comment_created");
    }
  }

  function threadHeading(it: InboxItem): string {
    if (it.source === "forgejo") return tr("mini.inbox_thread_reviews");
    if (it.source === "gh-webhook") return tr("mini.inbox_thread_checks");
    if (it.source === "homelab-alerts") return tr("mini.inbox_thread_alerts");
    return tr("mini.inbox_thread_deliveries");
  }

  function receiverReceiptLabel(src: InboxHookSource): string {
    const status = normalizeHookStatus(src.status);
    const label = tr(`mini.inbox_status_${status}`);
    const ts =
      status === "refused" || status === "blocked"
        ? src.refused_at
        : status === "accepted"
          ? src.accepted_at
          : undefined;
    const at = ts ? formatTimestamp(ts, lang, true) : "";
    return at ? `${label} · ${at}` : label;
  }

  function deliveryTimestamp(d: InboxDelivery): string {
    return mode === "detailed"
      ? formatTimestamp(d.at, lang, true)
      : timeClock(d.at, lang);
  }

  function formatTimestamp(iso: string, locale: string, detailed: boolean): string {
    const ms = Date.parse(iso);
    if (Number.isNaN(ms)) return "";
    try {
      return new Intl.DateTimeFormat(locale || "en", {
        ...(detailed ? { year: "numeric", month: "short", day: "numeric" } : { month: "short", day: "numeric" }),
        hour: "2-digit",
        minute: "2-digit",
      }).format(new Date(ms));
    } catch {
      return iso;
    }
  }

  const external = $derived(item ? isExternalInboxItem(item) : false);
  const isPeer = $derived(Boolean(item && (item.kind === "peer" || (external && item.kind !== "hook"))));
  const isHook = $derived(item?.kind === "hook");
  const deliveries = $derived(
    item?.kind === "hook" && Array.isArray(item.deliveries)
      ? item.deliveries
      : [],
  );
  const totalDeliveries = $derived(
    Math.max(deliveries.length, item?.thread?.count ?? 0),
  );
  const clippedDeliveries = $derived(
    deliveries.length > 0 && totalDeliveries > deliveries.length,
  );
  const receiver = $derived(
    item?.receiver_key
      ? sources.find((src) => src.key === item.receiver_key)
      : undefined,
  );
  const isCheckHook = $derived(
    Boolean(
      isHook &&
        (item?.source === "gh-webhook" ||
          deliveries.some((d) => d.kind === "check_run")),
    ),
  );
  const eligibleAsk = $derived(item ? isEligibleLocalAsk(item) : false);
  const blockingAsk = $derived(Boolean(item && item.kind === "ask" && !item.default_at));
  const countdown = $derived(
    item?.kind === "ask" && item.default_at ? defaultCountdown(item.default_at, now, lang) : "",
  );
  const detailTitle = $derived.by(() => {
    if (!item) return "";
    if (item.kind === "hook") {
      return item.thread?.title || item.title || tr("mini.inbox_hook_summary");
    }
    if (item.title) return item.title;
    if ((item.kind === "ask" || item.kind === "mention" || item.kind === "note") && item.hidden) {
      return tr("mini.inbox_hidden_content");
    }
    return "";
  });
</script>

<section class="panel" aria-label={tr("mini.inbox_details")}>
  <div class="panel-head">
    {#if wide}
      <h2 class="panel-heading">{tr("mini.inbox_details")}</h2>
      <fieldset class="seg mode-seg" aria-label={tr("mini.inbox_mode_label")}>
        <button type="button" aria-pressed={mode === "simple"} onclick={() => selectMode("simple")}>
          {tr("mini.inbox_mode_simple")}
        </button>
        <button type="button" aria-pressed={mode === "detailed"} onclick={() => selectMode("detailed")}>
          {tr("mini.inbox_mode_detailed")}
        </button>
      </fieldset>
    {:else}
      <button type="button" class="back-btn" onclick={onBack} aria-label={tr("mini.inbox_title")}>
        <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M15 5l-7 7 7 7" /></svg>
        <span>{tr("mini.inbox_title")}</span>
      </button>
    {/if}
  </div>

  <div class="reading" bind:this={readingEl} tabindex="-1">
    {#if !item}
      <div class="empty-detail">
        <svg viewBox="0 0 24 24" aria-hidden="true">
          <path d="M2 13h6l2 3h4l2-3h6M3 11l3-7h12l4 9v7H2v-7l1-2Z" />
        </svg>
        <h3>{tr("mini.inbox_select_title")}</h3>
        <p>{tr("mini.inbox_select_hint")}</p>
      </div>
    {:else}
      <article class="article">
        <div class="by">
          <span
            class="stamp"
            class:ask={blockingAsk}
            class:peer={isPeer}
            class:hook={isHook}
            aria-hidden="true"
          >
            {#if item.kind === "ask"}
              <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M7 3h10a5 5 0 0 1 5 5v6a5 5 0 0 1-5 5H9l-5 3v-4a5 5 0 0 1-2-4V8a5 5 0 0 1 5-5Z" /><path d="M9.6 9a2.5 2.5 0 1 1 4 1.7c-1 .6-1.6 1-1.6 2M12 15.5v.1" /></svg>
            {:else if isPeer}
              <svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="9.6" /><ellipse cx="12" cy="12" rx="4.5" ry="9.6" /><path d="M2.4 12h19.2M4 6.7q8 3 16 0M4 17.3q8-3 16 0" /></svg>
            {:else if isHook}
              {#if item.source === "gh-webhook"}
                <svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="9.2" /><path d="m8.6 12.2 2.3 2.3 4.6-4.8" /></svg>
              {:else if item.source === "homelab-alerts"}
                <svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="4" width="18" height="6.5" rx="2" /><rect x="3" y="13.5" width="18" height="6.5" rx="2" /><path d="M7 7.25h.01M7 16.75h.01M11 7.25h6M11 16.75h6" /></svg>
              {:else}
                <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M6 18V7a4 4 0 0 1 4-4h4m-4 10a4 4 0 0 1 4-4h3m-7 4a4 4 0 0 1-4 4" /><circle cx="17" cy="3.5" r="2.3" /><circle cx="19" cy="9" r="2.3" /><circle cx="6" cy="20" r="2.3" /></svg>
              {/if}
            {:else if item.kind === "mention"}
              <svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="4" /><path d="M16 8v5a3 3 0 0 0 6 0v-1a10 10 0 1 0-4.5 8.3" /></svg>
            {:else if item.kind === "timer"}
              <svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="13.4" r="8.2" /><path d="M10 2h4m-2 3V2m6 5 2-2m-8 4v5l3 2" /></svg>
            {:else if item.kind === "note"}
              <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M5 10a7 7 0 0 1 14 0v4l2 3H3l2-3ZM9 20q3 3 6 0" /></svg>
            {:else}
              <svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="5" width="18" height="14" rx="2.5" /><path d="m4 7 8 6 8-6" /></svg>
            {/if}
          </span>
          <div class="grow">
            <div class="id-row">
              <bdi class="sender-name">{displayName(item)}</bdi>
              {#if external}
                <span class="tag" class:peer={isPeer}>
                  <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M5 19 19 5M6 5h13v13" /></svg>
                  {tr("mini.inbox_origin_external")}
                </span>
              {:else if blockingAsk}
                <span class="tag ask">{tr("mini.inbox_kind_ask")}</span>
              {:else if item.kind === "ask" && item.default_at}
                <span class="tag quiet">{tr("mini.will_default")}</span>
              {:else if item.kind === "reply" || item.reply_to}
                <span class="tag">{tr("mini.inbox_kind_reply")}</span>
              {/if}
            </div>
            <div class="sub">
              {[isPeer ? tr("mini.inbox_kind_mail") : "", formatTimestamp(item.at, lang, false)].filter(Boolean).join(" · ")}
            </div>
          </div>
        </div>

        {#if isPeer}
          <div class="guard">
            {#if item.as}
              <svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="9.6" /><ellipse cx="12" cy="12" rx="4.5" ry="9.6" /><path d="M2.4 12h19.2M4 6.7q8 3 16 0M4 17.3q8-3 16 0" /></svg>
              <div>
                <strong><bdi>{tr("mini.inbox_as_user", { user: item.as })}</bdi></strong>
                <p>{tr("mini.inbox_peer_mapped_note", { user: item.as })}</p>
              </div>
            {:else}
              <svg viewBox="0 0 24 24" aria-hidden="true"><path d="m12 2 8 3v6c0 5-3.5 8-8 11-4.5-3-8-6-8-11V5ZM12 7v5m0 3v.1" /></svg>
              <div>
                <strong>{tr("mini.inbox_untrusted_peer")}</strong>
                <p>{tr("mini.inbox_peer_untrusted_note")}</p>
              </div>
            {/if}
          </div>
        {/if}

        {#if detailTitle}
          <h3 class="detail-title"><bdi>{detailTitle}</bdi></h3>
        {/if}

        {#if item.bead}
          <div class="trail">
            <svg viewBox="0 0 24 24" aria-hidden="true"><path d="m12 2 9 5v10l-9 5-9-5V7Zm0 20V12L3 7m9 5 9-5M7.5 4.5l9 5V13" /></svg>
            <bdi>{item.bead}</bdi>
          </div>
        {/if}

        {#if countdown}
          <p class="info">{tr("mini.inbox_default_in", { countdown })}</p>
        {/if}

        {#if item.answered_preview}
          <div class="reply-quote">
            <small>{tr("mini.inbox_in_reply_to")}</small>
            <p><bdi>{item.answered_preview}</bdi></p>
          </div>
        {/if}

        {#if isHook && deliveries.length > 0}
          <section class="thread-section" aria-label={threadHeading(item)}>
            <div class="thread-head">
              <h4>{threadHeading(item)}</h4>
              <small>{tr("mini.inbox_deliveries_count", { count: totalDeliveries })}</small>
            </div>
            {#if clippedDeliveries}
              <p class="clipped-note">
                {tr("mini.inbox_deliveries_clipped", {
                  shown: deliveries.length,
                  total: totalDeliveries,
                })}
              </p>
            {/if}
            <ol class="timeline">
              {#each deliveries as d (d.key)}
                <li class="event-row">
                  <span class="event-node" aria-hidden="true">
                    {#if d.kind === "pull_request_review"}
                      <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M6 18V7a4 4 0 0 1 4-4h4m-4 10a4 4 0 0 1 4-4h3m-7 4a4 4 0 0 1-4 4" /><circle cx="17" cy="3.5" r="2.2" /><circle cx="19" cy="9" r="2.2" /><circle cx="6" cy="20" r="2.2" /></svg>
                    {:else if d.kind === "issue_comment"}
                      <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M5 6h14a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H9l-4 3v-3H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2Z" /></svg>
                    {:else if d.kind === "check_run"}
                      <svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="9" /><path d="m8.6 12.2 2.3 2.3 4.6-4.8" /></svg>
                    {:else if d.kind === "alert"}
                      <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 3 2.8 19.5h18.4L12 3Zm0 6v4.8m0 3.2v.1" /></svg>
                    {:else}
                      <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M3 12h4l2.5-6 4 12 2.5-6H21" /></svg>
                    {/if}
                  </span>
                  <div class="event-body">
                    <div class="event-meta">
                      <span class="event-title">
                        {#if d.kind === "pull_request_review"}
                          <bdi class="ev-author">{d.author || tr("mini.inbox_unknown_sender")}</bdi>
                          <span class="ev-action">{reviewStateLabel(d.state)}</span>
                        {:else if d.kind === "issue_comment"}
                          <bdi class="ev-author">{d.author || tr("mini.inbox_unknown_sender")}</bdi>
                          <span class="ev-action">{commentStateLabel(d.state)}</span>
                        {:else if d.kind === "check_run"}
                          <span class="ev-author">{tr("mini.inbox_event_check_label")}</span>
                          <span class="ev-action">{inboxCheckStateLabel(d.state, tr)}</span>
                        {:else if d.kind === "alert"}
                          <span class="ev-author">{tr("mini.inbox_event_alert_label")}</span>
                          <span class="ev-action">{inboxAlertStateLabel(d.state, tr)}</span>
                        {:else}
                          <span class="ev-author">{tr("mini.inbox_event_generic")}</span>
                        {/if}
                      </span>
                      <time class="event-time">{deliveryTimestamp(d)}</time>
                    </div>
                    {#if d.excerpt}
                      <p class="event-excerpt"><bdi>{d.excerpt}</bdi></p>
                    {/if}
                  </div>
                </li>
              {/each}
            </ol>
          </section>
        {:else if item.excerpt}
          <p class="body"><bdi>{item.excerpt}</bdi></p>
        {:else if item.hidden && item.kind === "ask"}
          <div class="guard">
            <svg viewBox="0 0 24 24" aria-hidden="true"><rect x="4" y="10" width="16" height="11" rx="2" /><path d="M7 10V7a5 5 0 0 1 10 0v3m-5 5v2" /></svg>
            <div>{tr("mini.inbox_hidden_ask_note")}</div>
          </div>
        {:else if item.hidden && !detailTitle}
          <p class="body muted">{tr("mini.inbox_hidden_content")}</p>
        {/if}

        {#if mode === "detailed"}
          <dl class="data">
            <div class="pair">
              <dt>{tr("mini.inbox_meta_origin")}</dt>
              <dd>{tr(external ? "mini.inbox_origin_external" : "mini.inbox_origin_internal")}</dd>
            </div>
            <div class="pair">
              <dt>{tr("mini.inbox_meta_type")}</dt>
              <dd>{kindLabel(item.kind)}</dd>
            </div>
            <div class="pair">
              <dt>{tr("mini.inbox_meta_time")}</dt>
              <dd>{formatTimestamp(item.at, lang, true)}</dd>
            </div>
            {#if item.sender}
              <div class="pair">
                <dt>{tr("mini.inbox_meta_sender")}</dt>
                <dd><bdi>{item.sender}</bdi></dd>
              </div>
            {/if}
            {#if item.as}
              <div class="pair">
                <dt>{tr("mini.inbox_meta_mapped")}</dt>
                <dd><bdi>{item.as}</bdi></dd>
              </div>
            {/if}
            {#if item.source}
              <div class="pair">
                <dt>{tr("mini.inbox_meta_source")}</dt>
                <dd><bdi>{item.source}</bdi></dd>
              </div>
            {/if}
            {#if isHook && totalDeliveries > 0}
              <div class="pair">
                <dt>{tr("mini.inbox_meta_deliveries")}</dt>
                <dd>{totalDeliveries}</dd>
              </div>
            {/if}
            {#if isHook && receiver}
              <div class="pair">
                <dt>{tr("mini.inbox_meta_last_delivery")}</dt>
                <dd>{receiverReceiptLabel(receiver)}</dd>
              </div>
            {/if}
            {#if item.bead}
              <div class="pair">
                <dt>{tr("mini.inbox_meta_parcel")}</dt>
                <dd><bdi>{item.bead}</bdi></dd>
              </div>
            {/if}
            {#if item.reply_to}
              <div class="pair">
                <dt>{tr("mini.inbox_meta_reply_to")}</dt>
                <dd>{tr("mini.inbox_reply_to_seq", { seq: item.reply_to })}</dd>
              </div>
            {/if}
            {#if eligibleAsk}
              <div class="pair">
                <dt>{tr("mini.inbox_meta_delivery")}</dt>
                <dd>{tr("mini.inbox_delivery_chat")}</dd>
              </div>
            {/if}
          </dl>
        {/if}

        {#if isHook}
          <div class="guard">
            <svg viewBox="0 0 24 24" aria-hidden="true"><rect x="4" y="10" width="16" height="11" rx="2" /><path d="M7 10V7a5 5 0 0 1 10 0v3m-5 5v2" /></svg>
            <div>
              {tr(
                isCheckHook
                  ? "mini.inbox_hook_check_note"
                  : item.source === "forgejo"
                    ? "mini.inbox_hook_forgejo_readonly"
                    : "mini.inbox_hook_readonly",
              )}
            </div>
          </div>
        {/if}

        {#if eligibleAsk && !expired}
          <div class="actions">
            <button
              type="button"
              class="next-btn"
              disabled={openingAsk || stale || expired}
              onclick={() => {
                if (item.bead && item.card_id) openAskFor(item.bead, item.card_id);
              }}
            >
              <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M4 5h16v12H9l-5 4ZM8 9h8m-8 4h5" /></svg>
              <span>
                {openingCardID === item.card_id ? tr("mini.opening_ask") : tr("mini.open_ask")}
              </span>
            </button>
            <p class="info">{tr(stale ? "mini.inbox_open_ask_stale" : "mini.inbox_open_ask_hint")}</p>
          </div>
        {/if}
      </article>
    {/if}
  </div>

  {#if !wide}
    <div class="disclose">
      <fieldset class="seg" aria-label={tr("mini.inbox_mode_label")}>
        <button type="button" aria-pressed={mode === "simple"} onclick={() => selectMode("simple")}>
          {tr("mini.inbox_mode_simple")}
        </button>
        <button type="button" aria-pressed={mode === "detailed"} onclick={() => selectMode("detailed")}>
          {tr("mini.inbox_mode_detailed")}
        </button>
      </fieldset>
    </div>
  {/if}
</section>

<style>
  .panel {
    display: flex;
    flex: 1;
    flex-direction: column;
    min-width: 0;
    min-height: 0;
    background: var(--bg);
  }

  .panel-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    padding: calc(env(safe-area-inset-top) + 8px) 14px 8px;
    min-height: 60px;
    border-bottom: 1px solid var(--border-dim);
    flex-shrink: 0;
  }

  .panel-heading {
    margin: 0;
    font-size: 16px;
    font-weight: 650;
    letter-spacing: -0.02em;
  }

  .back-btn {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    min-width: 44px;
    min-height: 44px;
    padding: 6px 10px 6px 4px;
    border: 0;
    border-radius: 10px;
    background: transparent;
    color: var(--text);
    font: 650 17px var(--sans);
    cursor: pointer;
  }

  .back-btn svg {
    width: 22px;
    height: 22px;
    stroke: currentColor;
    stroke-width: 1.9;
    fill: none;
    stroke-linecap: round;
    stroke-linejoin: round;
    flex-shrink: 0;
  }

  .reading {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
  }

  .article {
    max-width: 720px;
    margin: 0 auto;
    padding: 20px 18px calc(24px + env(safe-area-inset-bottom));
    overflow-wrap: anywhere;
  }

  .by {
    display: flex;
    align-items: center;
    gap: 12px;
    margin-bottom: 18px;
  }

  .grow {
    flex: 1;
    min-width: 0;
  }

  .stamp {
    width: 42px;
    height: 42px;
    border-radius: 50%;
    background: var(--surface-2);
    color: var(--text-2);
    display: grid;
    place-items: center;
    flex-shrink: 0;
  }

  .stamp svg {
    width: 21px;
    height: 21px;
    stroke: currentColor;
    stroke-width: 1.8;
    fill: none;
    stroke-linecap: round;
    stroke-linejoin: round;
  }

  .stamp.peer,
  .stamp.hook {
    border-radius: 12px;
    background: var(--surface);
    border: 1px solid var(--border);
    color: var(--text);
  }

  .stamp.ask {
    border-radius: 12px;
    background: var(--wait-surface);
    color: var(--wait-text);
  }

  .id-row {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 7px;
    min-width: 0;
  }

  .sender-name {
    font-size: 16px;
    font-weight: 660;
    color: var(--text);
    overflow-wrap: anywhere;
    unicode-bidi: isolate;
  }

  .sub {
    margin-top: 2px;
    font-size: 12px;
    color: var(--muted);
  }

  .tag {
    display: inline-flex;
    align-items: center;
    gap: 3px;
    font-size: 11px;
    line-height: 1.5;
    font-weight: 580;
    padding: 0 6px;
    border-radius: 5px;
    border: 1px solid var(--border-strong);
    color: var(--text-2);
    flex-shrink: 0;
  }

  .tag svg {
    width: 12px;
    height: 12px;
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

  .detail-title {
    margin: 14px 0 0;
    font-size: 22px;
    line-height: 1.28;
    font-weight: 680;
    letter-spacing: -0.02em;
    color: var(--text);
  }

  .trail {
    display: flex;
    align-items: center;
    gap: 7px;
    margin-top: 9px;
    font-size: 13px;
    font-family: var(--mono);
    color: var(--muted);
  }

  .trail svg {
    width: 16px;
    height: 16px;
    stroke: currentColor;
    stroke-width: 1.8;
    fill: none;
    flex-shrink: 0;
  }

  .reply-quote {
    margin: 18px 0 10px;
    padding-left: 13px;
    border-left: 3px solid var(--border-strong);
    color: var(--muted);
  }

  .reply-quote small {
    font-size: 12px;
  }

  .reply-quote p {
    margin: 3px 0 0;
    color: var(--text-2);
    font-size: 14.5px;
    line-height: 1.5;
  }

  .body {
    margin: 14px 0 0;
    font-size: 15.5px;
    line-height: 1.6;
    color: var(--text-2);
    white-space: pre-wrap;
    overflow-wrap: anywhere;
  }

  .body.muted {
    color: var(--muted);
  }

  .thread-section {
    margin-top: 22px;
    padding-top: 18px;
    border-top: 1px solid var(--border-dim);
  }

  .thread-head {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: 10px;
    margin-bottom: 12px;
  }

  .thread-head h4 {
    margin: 0;
    font-size: 14px;
    font-weight: 660;
    color: var(--text);
  }

  .thread-head small {
    font-size: 12px;
    color: var(--muted);
    font-variant-numeric: tabular-nums;
  }

  .clipped-note {
    margin: 0 0 12px;
    padding: 7px 10px;
    border-radius: 8px;
    background: var(--surface);
    border: 1px solid var(--border-dim);
    color: var(--muted);
    font-size: 12px;
    line-height: 1.4;
  }

  .timeline {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 14px;
  }

  .event-row {
    display: flex;
    align-items: flex-start;
    gap: 11px;
    position: relative;
  }

  .event-row:not(:last-child)::before {
    content: "";
    position: absolute;
    left: 14px;
    top: 32px;
    bottom: -12px;
    width: 1px;
    background: var(--border);
  }

  .event-node {
    width: 28px;
    height: 28px;
    border-radius: 50%;
    background: var(--surface);
    border: 1px solid var(--border);
    color: var(--text-2);
    display: grid;
    place-items: center;
    flex-shrink: 0;
    position: relative;
    z-index: 1;
  }

  .event-node svg {
    width: 15px;
    height: 15px;
    stroke: currentColor;
    stroke-width: 1.85;
    fill: none;
    stroke-linecap: round;
    stroke-linejoin: round;
  }

  .event-body {
    flex: 1;
    min-width: 0;
    padding-top: 2px;
  }

  .event-meta {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: 6px 10px;
    flex-wrap: wrap;
  }

  .event-title {
    display: inline-flex;
    align-items: baseline;
    flex-wrap: wrap;
    gap: 5px;
    font-size: 13.5px;
    line-height: 1.4;
  }

  .ev-author {
    font-weight: 650;
    color: var(--text);
    unicode-bidi: isolate;
  }

  .ev-action {
    color: var(--muted);
  }

  .event-time {
    font-size: 11.5px;
    font-family: var(--mono);
    color: var(--muted);
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
  }

  .event-excerpt {
    margin: 5px 0 0;
    font-size: 14.5px;
    line-height: 1.52;
    color: var(--text-2);
    white-space: pre-wrap;
    overflow-wrap: anywhere;
  }

  .info {
    margin: 10px 0 0;
    font-size: 12.5px;
    line-height: 1.5;
    color: var(--muted);
  }

  .guard {
    display: flex;
    align-items: flex-start;
    gap: 10px;
    margin-top: 16px;
    padding: 13px;
    border-radius: 11px;
    background: var(--surface);
    border: 1px solid var(--border-dim);
    font-size: 13px;
    line-height: 1.5;
    color: var(--text-2);
  }

  .guard svg {
    width: 18px;
    height: 18px;
    margin-top: 2px;
    stroke: currentColor;
    stroke-width: 1.8;
    fill: none;
    stroke-linecap: round;
    stroke-linejoin: round;
    flex-shrink: 0;
  }

  .guard strong {
    display: block;
    color: var(--text);
    font-weight: 640;
  }

  .guard p {
    margin: 3px 0 0;
  }

  .data {
    margin: 20px 0 0;
    padding: 2px 14px;
    border: 1px solid var(--border);
    border-radius: 12px;
  }

  .pair {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: 12px;
    padding: 10px 0;
    font-size: 13px;
  }

  .pair + .pair {
    border-top: 1px solid var(--border-dim);
  }

  dt {
    color: var(--muted);
    flex-shrink: 0;
  }

  dd {
    margin: 0;
    font: 12px/1.5 var(--mono);
    color: var(--text);
    text-align: right;
    max-width: 66%;
    overflow-wrap: anywhere;
  }

  .actions {
    display: flex;
    flex-direction: column;
    gap: 9px;
    margin-top: 22px;
  }

  .actions .info {
    margin: 0;
    text-align: center;
  }

  .next-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 9px;
    min-height: 49px;
    padding: 10px 18px;
    border: 0;
    border-radius: 11px;
    background: var(--text);
    color: var(--bg);
    font: 640 14.5px var(--sans);
    cursor: pointer;
  }

  .next-btn svg {
    width: 18px;
    height: 18px;
    stroke: currentColor;
    stroke-width: 1.9;
    fill: none;
    stroke-linecap: round;
    stroke-linejoin: round;
    flex-shrink: 0;
  }

  .next-btn:disabled {
    opacity: 0.5;
    cursor: default;
  }

  .seg {
    display: flex;
    align-items: center;
    gap: 2px;
    margin: 0;
    padding: 3px;
    border: 0;
    border-radius: 12px;
    background: var(--surface);
  }

  .seg button {
    flex: 1;
    min-width: 44px;
    min-height: 44px;
    padding: 6px 12px;
    border: 0;
    border-radius: 9px;
    background: transparent;
    color: var(--muted);
    font: 580 13px var(--sans);
    white-space: nowrap;
    cursor: pointer;
  }

  .seg button[aria-pressed="true"] {
    background: var(--bg);
    color: var(--text);
    font-weight: 650;
    box-shadow: 0 1px 3px rgba(0, 0, 0, 0.14);
  }

  .mode-seg {
    min-width: 196px;
  }

  .disclose {
    border-top: 1px solid var(--border);
    padding: 10px 16px calc(10px + env(safe-area-inset-bottom));
    background: var(--bg);
    flex-shrink: 0;
  }

  .disclose .seg {
    max-width: 380px;
    margin: 0 auto;
  }

  .empty-detail {
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 8px;
    text-align: center;
    color: var(--muted);
    min-height: 300px;
    padding: 32px 20px;
  }

  .empty-detail svg {
    width: 32px;
    height: 32px;
    stroke: currentColor;
    stroke-width: 1.7;
    fill: none;
  }

  .empty-detail h3 {
    margin: 0;
    font-size: 16px;
    color: var(--text);
  }

  .empty-detail p {
    margin: 0;
    font-size: 13px;
    max-width: 280px;
  }

  @media (min-width: 821px) {
    .panel-head {
      padding-inline: 28px;
      min-height: 70px;
    }

    .article {
      padding: 28px 34px;
    }

    .detail-title {
      font-size: 26px;
    }

    .actions {
      align-items: flex-start;
    }

    .actions .info {
      text-align: left;
    }
  }
</style>
