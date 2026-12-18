<script lang="ts">
  import type { InboxTopic, InboxTopicMessage, Translate } from "./api";
  import KeptPages from "./KeptPages.svelte";

  interface Props {
    topic: InboxTopic;
    external: boolean;
    lang: string;
    tr: Translate;
  }

  let { topic, external, lang, tr }: Props = $props();

  let listEl = $state<HTMLOListElement>();

  const bySeq = $derived(new Map(topic.messages.map((m) => [m.seq, m])));
  const latest = $derived(topic.messages.at(-1));

  function format(iso: string, opts: Intl.DateTimeFormatOptions): string {
    const ms = Date.parse(iso);
    if (Number.isNaN(ms)) return "";
    try {
      return new Intl.DateTimeFormat(lang || "en", opts).format(new Date(ms));
    } catch {
      return "";
    }
  }

  function quoteText(m: InboxTopicMessage): string {
    return m.excerpt || (m.hidden ? tr("mini.inbox_hidden_content") : "");
  }

  // jump moves focus to the quoted message of this transcript; it never
  // fetches, opens or marks anything.
  function jump(seq: string) {
    const target = Array.from(
      listEl?.querySelectorAll<HTMLElement>("li[data-seq]") ?? [],
    ).find((el) => el.dataset.seq === seq);
    if (!target) return;
    const reduce = window.matchMedia?.("(prefers-reduced-motion: reduce)").matches;
    target.scrollIntoView({ block: "center", behavior: reduce ? "auto" : "smooth" });
    target.focus({ preventScroll: true });
  }
</script>

{#snippet attribution(m: InboxTopicMessage)}
  {#if m.origin !== "internal"}
    <span class="trust">
      <svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="9.6" /><ellipse cx="12" cy="12" rx="4.5" ry="9.6" /><path d="M2.4 12h19.2M4 6.7q8 3 16 0M4 17.3q8-3 16 0" /></svg>
      <span>{tr("mini.inbox_origin_external")}</span>
      <span aria-hidden="true">·</span>
      {#if m.as}
        <bdi>{tr("mini.inbox_topic_mapped_as", { user: m.as })}</bdi>
      {:else}
        <span>{tr("mini.inbox_untrusted_peer")}</span>
      {/if}
    </span>
  {/if}
{/snippet}

<article class="topic" aria-label={tr("mini.inbox_topic_between", { a: topic.a, b: topic.b })}>
  <div class="kicker">
    {#if external}
      <svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="9.6" /><ellipse cx="12" cy="12" rx="4.5" ry="9.6" /><path d="M2.4 12h19.2M4 6.7q8 3 16 0M4 17.3q8-3 16 0" /></svg>
    {:else}
      <svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="5" width="18" height="14" rx="2.5" /><path d="m4 7 8 6 8-6" /></svg>
    {/if}
    <span>{tr("mini.inbox_kind_topic")}</span>
    <span class="tag" class:peer={external}>
      {tr(external ? "mini.inbox_origin_external" : "mini.inbox_origin_internal")}
    </span>
  </div>

  <h3 class="pair">
    <bdi>{topic.a}</bdi>
    <svg class="swap" viewBox="0 0 24 24" aria-hidden="true"><path d="M7 8 3 12l4 4M17 8l4 4-4 4M3 12h18" /></svg>
    <bdi>{topic.b}</bdi>
  </h3>
  <div class="sub">
    <span>
      {tr(topic.clipped || topic.sent_unavailable ? "mini.inbox_topic_count_recent" : "mini.inbox_topic_count", {
        count: topic.messages.length,
      })}
    </span>
    {#if latest}
      <span>{format(latest.at, { year: "numeric", month: "short", day: "numeric" })}</span>
    {/if}
  </div>

  {#if topic.sent_unavailable}
    <p class="note">{tr("mini.inbox_topic_sent_unavailable")}</p>
  {/if}
  {#if topic.clipped}
    <p class="note">{tr("mini.inbox_topic_clipped")}</p>
  {/if}

  <ol class="msgs" bind:this={listEl}>
    {#each topic.messages as m (m.seq)}
      {@const quoted = m.reply_to ? bySeq.get(m.reply_to) : undefined}
      {@const from = m.from || tr("mini.inbox_unknown_sender")}
      <li
        class="msg"
        class:first={m.from_a}
        data-seq={m.seq}
        tabindex="-1"
        aria-label={tr("mini.inbox_topic_message", { from, to: m.to ?? "" })}
      >
        <div class="head">
          <bdi class="from">{from}</bdi>
          {#if m.to}
            <svg class="arrow" viewBox="0 0 24 24" aria-hidden="true"><path d="M4 12h15m-5-5 5 5-5 5" /></svg>
            <bdi class="to">{m.to}</bdi>
          {/if}
          <time datetime={m.at}>{format(m.at, { hour: "2-digit", minute: "2-digit" })}</time>
        </div>
        {@render attribution(m)}
        {#if quoted}
          <button
            type="button"
            class="quote"
            aria-label={tr("mini.inbox_topic_jump", { seq: quoted.seq })}
            onclick={() => jump(quoted.seq)}
          >
            <span class="quote-head">
              <svg viewBox="0 0 24 24" aria-hidden="true"><path d="m15 6-6 6 6 6" /></svg>
              {tr("mini.inbox_topic_reply_to", { seq: quoted.seq })}
            </span>
            {@render attribution(quoted)}
            {#if quoteText(quoted)}
              <span class="quote-text"><bdi>{quoteText(quoted)}</bdi></span>
            {/if}
          </button>
        {:else if m.reply_to || m.reply_unavailable}
          <p class="quote gone">{tr("mini.inbox_topic_reply_unavailable")}</p>
        {/if}
        {#if m.excerpt}
          <p class="text"><bdi>{m.excerpt}</bdi></p>
        {:else if m.hidden}
          <p class="text muted">{tr("mini.inbox_hidden_content")}</p>
        {/if}
        <KeptPages pages={m.pages} {tr} />
      </li>
    {/each}
  </ol>
</article>

<style>
  .topic {
    max-width: 710px;
    margin: 0 auto;
    padding: 20px 18px calc(24px + var(--sa-b));
    overflow-wrap: anywhere;
  }

  .kicker {
    flex-wrap: wrap;
    display: flex;
    align-items: center;
    gap: 8px;
    font-size: 0.9375rem;
    color: var(--muted);
  }

  .kicker svg,
  .swap,
  .arrow,
  .trust svg,
  .quote-head svg {
    stroke: currentColor;
    stroke-width: 1.8;
    fill: none;
    stroke-linecap: round;
    stroke-linejoin: round;
    flex-shrink: 0;
  }

  .kicker svg {
    width: 18px;
    height: 18px;
  }

  .tag {
    font-size: 0.9375rem;
    line-height: 1.5;
    font-weight: 600;
    padding: 0 6px;
    border-radius: 5px;
    border: 1px solid var(--border-strong);
    color: var(--text-2);
  }

  .tag.peer {
    background: var(--surface);
  }

  .pair {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 4px 10px;
    margin: 14px 0 0;
    font-size: 1.375rem;
    line-height: 1.28;
    font-weight: 680;
    letter-spacing: -0.02em;
    color: var(--text);
  }

  .pair bdi {
    unicode-bidi: isolate;
    min-width: 0;
  }

  .swap {
    width: 24px;
    height: 24px;
    color: var(--muted);
  }

  .sub {
    display: flex;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 4px 12px;
    margin-top: 6px;
    font-size: 0.9375rem;
    color: var(--muted);
  }

  .note {
    margin: 14px 0 0;
    padding: 9px 12px;
    border-radius: 8px;
    background: var(--surface-2);
    font-size: 0.9375rem;
    color: var(--text-2);
  }

  .msgs {
    list-style: none;
    margin: 16px 0 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 12px;
  }

  .msg {
    padding: 12px 14px;
    border-radius: 8px;
    border-left: 3px solid var(--border-strong);
    background: var(--inset);
    outline: none;
  }

  .msg.first {
    border-left-color: var(--accent);
    background: var(--selected);
  }

  .msg:focus {
    box-shadow: 0 0 0 2px var(--focus-ring);
  }

  .head {
    display: flex;
    align-items: baseline;
    flex-wrap: wrap;
    gap: 2px 7px;
    font-size: 0.9375rem;
    color: var(--text-2);
  }

  .from {
    font-weight: 660;
    color: var(--text);
    unicode-bidi: isolate;
  }

  .msg.first .from {
    color: var(--accent);
  }

  .to {
    unicode-bidi: isolate;
  }

  .arrow {
    width: 14px;
    height: 14px;
    align-self: center;
    color: var(--muted);
  }

  .head time {
    margin-left: auto;
    font-size: 0.9375rem;
    color: var(--muted);
    font-variant-numeric: tabular-nums;
  }

  .trust {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 5px;
    margin-top: 5px;
    font-size: 0.9375rem;
    font-weight: 600;
    color: var(--wait-text);
  }

  .trust svg {
    width: 14px;
    height: 14px;
  }

  .quote {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: 2px;
    width: 100%;
    min-height: var(--ctl);
    margin-top: 9px;
    padding: 7px 10px;
    border: 0;
    border-radius: 6px;
    background: var(--surface-2);
    color: var(--text-2);
    font: inherit;
    font-size: 0.9375rem;
    text-align: start;
    cursor: pointer;
  }

  .quote:focus-visible {
    outline: 2px solid var(--focus-ring);
    outline-offset: 2px;
  }

  .quote.gone {
    min-height: 0;
    cursor: default;
    color: var(--muted);
    font-style: italic;
  }

  .quote-head {
    display: inline-flex;
    align-items: center;
    gap: 3px;
    font-weight: 600;
    color: var(--accent);
  }

  .quote-head svg {
    width: 13px;
    height: 13px;
    stroke-width: 2.2;
  }

  .quote-text {
    display: -webkit-box;
    -webkit-line-clamp: 2;
    line-clamp: 2;
    -webkit-box-orient: vertical;
    overflow: hidden;
  }

  .text {
    margin: 8px 0 0;
    font-size: 1.0rem;
    line-height: 1.55;
    color: var(--text);
    white-space: pre-wrap;
    overflow-wrap: anywhere;
  }

  .text.muted {
    color: var(--muted);
  }
</style>
