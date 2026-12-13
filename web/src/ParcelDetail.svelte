<script lang="ts">
  import { type BeadAsk, type Detail, defaultCountdown, type Move, noteInActions, type Screen, type Translate } from "./api";
  import BeadActions from "./BeadActions.svelte";
  import MediaGallery from "./MediaGallery.svelte";
  import StatusDot from "./StatusDot.svelte";
  import TimelineGap from "./TimelineGap.svelte";
  import TimelineStop from "./TimelineStop.svelte";
  import { webApp } from "./telegram";
  import { type StopRow, timelineRows } from "./timeline";

  let {
    detail,
    tr,
    reduceMotion,
    onToggle,
    loadMedia,
    loadScreen,
    interruptSession,
    now,
    lang,
    writeBead,
    addNote,
    toggleHold,
    cancelBead,
    writing,
    openAsk,
    openingAsk,
    openingCardID = "",
    openDetail,
    simple = false,
    mediaIndex = $bindable(),
    mediaCompare = $bindable(),
    mediaNoteOpen = $bindable(false),
    composingNote = $bindable(false),
  }: {
    detail: Detail; tr: Translate; reduceMotion: boolean; onToggle: () => void;
    loadMedia: (bead: string, hash: string, signal: AbortSignal) => Promise<Blob>;
    loadScreen: (bead: string, signal: AbortSignal) => Promise<Screen>;
    interruptSession: (bead: string) => Promise<void>;
    mediaIndex: number | undefined;
    mediaCompare: [number, number] | undefined;
    mediaNoteOpen?: boolean;
    composingNote?: boolean;
    now: number;
    lang: string;
    writeBead: (move?: Move, note?: string, revision?: string) => void;
    addNote: (text: string) => Promise<boolean>;
    toggleHold: (hold: boolean, revision?: string) => void;
    cancelBead: (reason: string, revision?: string) => void;
    writing: boolean;
    openAsk: (cardID: string) => void;
    openingAsk: boolean;
    openingCardID?: string;
    openDetail: (id: string) => void;
    simple?: boolean;
  } = $props();

  let noteText = $state("");
  let commitsExpanded = $state<boolean | undefined>(undefined);
  let noteArea = $state<HTMLTextAreaElement>();
  let lastDetailID = "";

  // A freshly opened composer is brought into view and focused so typing (and
  // Escape, which a focused field keeps from closing the reader) works at once.
  $effect(() => {
    if (!composingNote || !noteArea) return;
    noteArea.scrollIntoView({ block: "center", behavior: reduceMotion ? "auto" : "smooth" });
    noteArea.focus({ preventScroll: true });
  });

  $effect(() => {
    const id = detail.id;
    if (id !== lastDetailID) {
      lastDetailID = id;
      composingNote = false;
      noteText = "";
      commitsExpanded = undefined;
    }
  });

  function isSafeHTTP(raw: string): boolean {
    try {
      const u = new URL(raw);
      return (u.protocol === "http:" || u.protocol === "https:") && !u.username && !u.password;
    } catch {
      return false;
    }
  }

  function hostOf(raw: string): string {
    try {
      return new URL(raw).hostname;
    } catch {
      return raw;
    }
  }

  function openExternal(event: MouseEvent, url: string) {
    if (webApp?.openLink) {
      event.preventDefault();
      webApp.openLink(url);
    }
  }

  async function submitNote(event: SubmitEvent) {
    event.preventDefault();
    if (writing || !noteText.trim()) return;
    if (await addNote(noteText)) {
      noteText = "";
      composingNote = false;
    }
  }
  const openAsks = $derived(detail.asks?.filter((item) => !item.default_at && !item.answered_at) ?? []);
  const defaults = $derived(detail.asks?.filter((item) => item.default_at ||
    (item.answered_at && now - Date.parse(item.answered_at) <= 72 * 60 * 60 * 1000)) ?? []);
  const stops = $derived(detail.stops ?? []);
  const rows = $derived(timelineRows(stops, detail.id));
  // Expanded history gaps, by boundary key: kept across same-key refreshes,
  // dropped once a replan removes the gap, reset per parcel.
  let openGaps = $state<Set<string>>(new Set());
  $effect(() => {
    const keys = new Set(rows.flatMap((row) => (row.kind === "gap" ? [row.key] : [])));
    if ([...openGaps].some((key) => !keys.has(key))) openGaps = new Set([...openGaps].filter((key) => keys.has(key)));
  });
  function toggleGap(key: string) {
    const next = new Set(openGaps);
    if (!next.delete(key)) next.add(key);
    openGaps = next;
    onToggle();
  }
  const meta = $derived([detail.id, detail.depot,
    detail.revision && tr("mini.revision", { value: detail.revision.slice(0, 6) }),
    detail.eta ? tr("mini.eta", { value: detail.eta }) : detail.late,
  ].filter(Boolean).join(" · "));
  const showActions = $derived(!!detail.revision && detail.status !== "closed");
  const noteBeside = $derived(noteInActions(detail));
  const commitsOpen = $derived(commitsExpanded ?? !simple);
  const gateState = $derived.by(() => {
    const gate = detail.gate;
    if (!gate) return undefined;
    const sha = gate.sha.slice(0, 7);
    if (!gate.exact_head) {
      return { kind: "stale" as const, glyph: "!", label: tr("mini.gate_stale", { sha }), line: gate.line };
    }
    if (gate.status === "fail") {
      return { kind: "fail" as const, glyph: "✕", label: tr("mini.gate_fail", { sha }), line: gate.line };
    }
    return { kind: "pass" as const, glyph: "✓", label: tr("mini.gate_pass", { sha }), line: gate.line };
  });
  const expertState = $derived.by(() => {
    const rev = detail.expert_review;
    if (!rev) return undefined;
    const sha = rev.sha ? rev.sha.slice(0, 7) : "";
    const verdict =
      rev.verdict === "accepted"
        ? tr("mini.expert_verdict_accepted")
        : rev.verdict === "findings"
          ? tr("mini.expert_verdict_findings")
          : "";
    if (rev.status === "match" && sha && rev.verdict === "findings") {
      return {
        kind: "findings" as const,
        glyph: "!",
        label: tr("mini.expert_match", { verdict, sha }),
        title: rev.author ? `${rev.author} · ${rev.sha}` : rev.sha,
      };
    }
    if (rev.status === "match" && sha) {
      return {
        kind: "match" as const,
        glyph: "✓",
        label: verdict
          ? tr("mini.expert_match", { verdict, sha })
          : tr("mini.expert_match_sha", { sha }),
        title: rev.author ? `${rev.author} · ${rev.sha}` : rev.sha,
      };
    }
    if (rev.status === "stale" && sha) {
      return {
        kind: "stale" as const,
        glyph: "!",
        label: tr("mini.expert_stale", { sha }),
        title: rev.author ? `${rev.author} · ${rev.sha}` : rev.sha,
      };
    }
    return {
      kind: "unknown" as const,
      glyph: "?",
      label: tr("mini.expert_unknown"),
      title: rev.author ?? "",
    };
  });
  const landingState = $derived.by(() => {
    const lt = detail.landing_test;
    if (!lt) return undefined;
    const sha = lt.sha ? lt.sha.slice(0, 7) : "";
    if (lt.status === "pass") {
      return {
        kind: "pass" as const,
        glyph: "✓",
        label: sha ? tr("mini.landing_pass", { sha }) : tr("mini.landing_pass_nosha"),
        line: lt.line ?? "",
      };
    }
    if (lt.status === "fail") {
      return {
        kind: "fail" as const,
        glyph: "✕",
        label: sha ? tr("mini.landing_fail", { sha }) : tr("mini.landing_fail_nosha"),
        line: lt.line ?? "",
      };
    }
    return {
      kind: "unknown" as const,
      glyph: "?",
      label: tr("mini.landing_unknown"),
      line: lt.line ?? "",
    };
  });
  const outboundLinks = $derived.by(() => {
    const items: { url: string; label: string }[] = [];
    const seen = new Set<string>();
    for (const link of detail.links ?? []) {
      if (!link.url || !isSafeHTTP(link.url) || seen.has(link.url)) continue;
      seen.add(link.url);
      const text = [link.kind, link.source].filter(Boolean).join(" · ") || hostOf(link.url);
      items.push({ url: link.url, label: `${text} ↗` });
    }
    return items;
  });
  const hasChangeCard = $derived(Boolean(
    gateState || expertState || landingState || detail.head_sha || detail.commits?.length || detail.diff_stat || outboundLinks.length,
  ));
  const children = $derived(detail.children ?? []);
  const childDone = $derived(
    detail.child_summary?.done_count ?? children.filter((c) => c.status === "closed").length,
  );
  const childTotal = $derived(detail.child_summary?.total_count ?? children.length);
</script>

{#snippet askPreview(item: BeadAsk)}
  {#if item.weighty}
    <div class="ask-weighty">
      <div class="ask-weighty-title">⚠ {tr("mini.ask_weighty_notice")}</div>
      {#if item.weight_lines?.length}
        <ul class="ask-weight-lines">
          {#each item.weight_lines as line, i (`${i}:${line}`)}
            <li>{line}</li>
          {/each}
        </ul>
      {/if}
    </div>
  {/if}
  {#if item.options?.length}
    <div class="ask-options-head">{tr("mini.ask_options")}</div>
    <ol class="ask-options">
      {#each item.options as opt (opt.number)}
        <li class:recommended={opt.recommended}>
          <div class="ask-opt-row">
            <span class="ask-opt-num">{opt.number}.</span>
            <span class="ask-opt-label">{opt.label}</span>
            {#if opt.recommended}
              <span class="ask-rec-pill">{tr("mini.ask_recommended")}</span>
            {/if}
          </div>
          {#if opt.consequence}
            <div class="ask-opt-consequence">{opt.consequence}</div>
          {/if}
        </li>
      {/each}
    </ol>
  {/if}
  {#if item.why}
    <div class="ask-why">{tr("mini.ask_why", { why: item.why })}</div>
  {/if}
{/snippet}

<div class="detail-head" class:attention-wait={detail.state === "wait"} class:attention-fault={detail.state === "fault"}>
  <div class="detail-meta"><StatusDot tone={detail.state} {tr} />{meta}</div>
  <h2>{detail.title || detail.id}</h2>
  {#if detail.stage}<div class="detail-stage">{detail.stage}</div>{/if}
</div>

{#each openAsks as item (item.card_id)}
    {@const rich = !!(item.options?.length || item.why || item.weighty)}
    <div class="ask-banner" class:ask-banner-rich={rich} class:ask-banner-weighty={item.weighty}>
      <div class="ask-banner-body">
        <div class="ask-banner-meta">{[tr("mini.ask_label", { n: item.ask }), item.asker].filter(Boolean).join(" · ")}</div>
        {#if item.question}<div class="ask-question">{item.question}</div>{/if}
        {@render askPreview(item)}
      </div>
      {#if openAsks.length > 1}
        <button type="button" class="ask-open-btn" disabled={openingAsk} onclick={() => openAsk(item.card_id)}>
          {tr(openingCardID === item.card_id ? "mini.opening_ask" : "mini.open_ask_num", { n: item.ask })}
        </button>
      {/if}
    </div>
{/each}

{#if showActions}
  <BeadActions stage={detail.stage} revision={detail.revision ?? ""} hold={!!detail.hold} moves={detail.moves ?? []}
    canRelease={!!detail.can_release} busy={writing} submit={writeBead} {toggleHold} {cancelBead} {tr}
    onNote={noteBeside ? () => { composingNote = !composingNote; } : undefined} noteOpen={composingNote} />
{/if}

{#if composingNote}
  <div class="note-box">
    <form class="note-form" onsubmit={submitNote}>
      <textarea rows="2" maxlength="1200" required disabled={writing} bind:this={noteArea}
        placeholder={tr("mini.note_placeholder")} bind:value={noteText}></textarea>
      <div class="note-actions">
        <button type="button" class="outline-action" disabled={writing}
          onclick={() => { composingNote = false; noteText = ""; }}>{tr("mini.cancel_action")}</button>
        <button type="submit" class="outline-action note-send" disabled={writing || !noteText.trim()}>
          {tr("mini.send_note")}
        </button>
      </div>
    </form>
  </div>
{/if}

{#if defaults.length || children.length}
<div class="flow">
{#each defaults as item (item.card_id)}
  {@const countdown = item.default_at ? defaultCountdown(item.default_at, now, lang) : ""}
  {@const pendingDefault = !item.answered_at && !!item.default_at}
  {@const rich = pendingDefault && !!(item.options?.length || item.why || item.weighty)}
  <div class="quiet-ask" class:quiet-ask-rich={rich} class:ask-banner-weighty={rich && item.weighty}>
    <div class="quiet-ask-body">
      <span class="quiet-tag">{tr(item.answered_at ? "mini.taken_default" : "mini.will_default")}{countdown ? ` · ${countdown}` : ""}</span>
      {#if item.question}<div class="quiet-question">{item.question}</div>{/if}
      {#if pendingDefault}
        {@render askPreview(item)}
      {/if}
    </div>
    <button type="button" class="outline-action" disabled={openingAsk} onclick={() => openAsk(item.card_id)}>
      {tr(openingCardID === item.card_id ? "mini.opening_ask" : item.answered_at ? "mini.change_default" : "mini.open_ask")}
    </button>
  </div>
{/each}

{#if children.length}
  <section class="children-card" aria-label={tr("mini.children_heading")}>
    <div class="children-head">
      <h3>{tr("mini.children_heading")}</h3>
      <span class="children-progress">{tr("mini.children_progress", { done: childDone, total: childTotal })}</span>
    </div>
    <ul class="child-list">
      {#each children as child (child.id)}
        <li>
          <button type="button" class="child-row" class:child-done={child.status === "closed"} onclick={() => openDetail(child.id)}>
            <StatusDot tone={child.state} {tr} />
            <span class="child-main">
              <span class="child-top">
                <code class="child-id">{child.id}</code>
                {#if child.stage}<span class="child-stage">{child.stage}</span>{/if}
              </span>
              <span class="child-title">{child.title || child.id}</span>
            </span>
            <span class="child-chevron" aria-hidden="true">›</span>
          </button>
        </li>
      {/each}
    </ul>
  </section>
{/if}
</div>
{/if}

{#if stops.length || hasChangeCard || detail.media?.length}
<div class="panes">
{#if stops.length}
<section class="timeline-region" aria-label={tr("mini.timeline_heading")}>
  <h3 class="region-head">{tr("mini.timeline_heading")}</h3>
  <ol class="timeline">
    {#snippet stopItem(row: StopRow)}
      <TimelineStop stop={row.stop} {tr} {reduceMotion} {onToggle} {loadScreen} {interruptSession}
        bead={detail.id} live={detail.working ?? false} last={row.index === stops.length - 1} />
    {/snippet}
    {#each rows as row (row.key)}
      {#if row.kind === "gap"}
        <TimelineGap gap={row} open={openGaps.has(row.key)} {tr} onclick={() => toggleGap(row.key)} />
        {#if openGaps.has(row.key)}
          {#each row.rows as inner (inner.key)}{@render stopItem(inner)}{/each}
        {/if}
      {:else}
        {@render stopItem(row)}
      {/if}
    {/each}
  </ol>
</section>
{/if}
{#if hasChangeCard || detail.media?.length}
<section class="evidence-region" aria-label={tr("mini.evidence_heading")}>
{#if hasChangeCard}
  <section class="change-card" aria-label={tr("mini.diff_summary")}>
    {#if expertState || landingState || gateState || detail.head_sha}
      <div class="change-meta">
        {#if expertState}
          <span class={["expert-pill", `expert-${expertState.kind}`]} title={expertState.title || undefined}>
            <span aria-hidden="true">{expertState.glyph}</span>
            {expertState.label}
          </span>
        {/if}
        {#if landingState}
          <span class={["landing-pill", `landing-${landingState.kind}`]} title={landingState.line || undefined}>
            <span aria-hidden="true">{landingState.glyph}</span>
            {landingState.label}
          </span>
        {/if}
        {#if gateState}
          <span class={["gate-pill", `gate-${gateState.kind}`]} title={gateState.line}>
            <span aria-hidden="true">{gateState.glyph}</span>
            {gateState.label}
          </span>
        {/if}
        {#if detail.head_sha}
          <code class="head-sha">@{detail.head_sha.slice(0, 7)}</code>
        {/if}
      </div>
    {/if}
    {#if detail.commits?.length}
      <div class="commits-block">
        <button type="button" class="commits-toggle" aria-expanded={commitsOpen} onclick={() => {
          commitsExpanded = !commitsOpen;
          onToggle();
        }}>
          <span>{tr("mini.commits")} · {detail.commits.length}</span>
          <span class="commits-caret" aria-hidden="true">{commitsOpen ? "▾" : "▸"}</span>
        </button>
        {#if commitsOpen}
          <ul class="commit-list">
            {#each detail.commits as commit (commit.sha)}
              <li>
                <code class="commit-sha">{commit.sha}</code>
                <span class="commit-subject">{commit.subject}</span>
              </li>
            {/each}
          </ul>
        {/if}
      </div>
    {/if}
    {#if detail.diff_stat}
      <h3>{tr("mini.diff_summary")}</h3>
      <pre>{detail.diff_stat}</pre>
    {/if}
    {#if outboundLinks.length}
      <div class="links-block">
        <h3>{tr("mini.links")}</h3>
        <div class="link-chips">
          {#each outboundLinks as item (item.url)}
            <a class="outline-action link-chip" href={item.url}
              target="_blank" rel="noopener noreferrer"
              onclick={(event) => openExternal(event, item.url)}>{item.label}</a>
          {/each}
        </div>
      </div>
    {/if}
  </section>
{/if}

{#if detail.media?.length}
  <MediaGallery bead={detail.id} items={detail.media} {tr} {loadMedia} {addNote} {writing} bind:index={mediaIndex} bind:comparePair={mediaCompare} bind:noteOpen={mediaNoteOpen} />
{/if}
</section>
{/if}
</div>
{/if}

<style>
  .detail-head {
    background: var(--surface);
    border: 1px solid var(--border-dim);
    border-radius: 11px;
    padding: 10px 12px;
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .detail-head.attention-wait { border-left: 2px solid var(--wait); }
  .detail-head.attention-fault { border-left: 2px solid var(--fault); }

  .detail-head h2 {
    margin: 0;
    font-size: 14.5px;
    font-weight: 620;
    line-height: 1.32;
    color: var(--text);
  }

  .detail-meta {
    display: flex;
    flex-wrap: wrap;
    gap: 6px;
    align-items: center;
    font-family: var(--mono);
    font-size: 11px;
    color: var(--text-2);
  }

  .ask-banner {
    background: rgba(211, 96, 47, 0.1);
    border: 1px solid rgba(211, 96, 47, 0.35);
    border-radius: 8px;
    padding: 8px 9px;
    font-size: 12px;
    color: var(--text);
    line-height: 1.35;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
  }

  .ask-banner-rich {
    flex-direction: column;
    align-items: stretch;
  }

  .ask-banner-weighty {
    border-color: rgba(229, 103, 90, 0.5);
  }

  .ask-banner-body {
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .ask-question {
    font-weight: 550;
  }

  .ask-weighty {
    margin-top: 7px;
    padding: 7px 8px;
    border-radius: 7px;
    border: 1px solid rgba(229, 103, 90, 0.45);
    background: rgba(229, 103, 90, 0.12);
    color: var(--fault-text);
  }

  .ask-weighty-title {
    font-weight: 600;
    font-size: 11.5px;
  }

  .ask-weight-lines {
    margin: 4px 0 0;
    padding-left: 16px;
    font-size: 11.5px;
    color: var(--text);
    display: flex;
    flex-direction: column;
    gap: 2px;
  }

  .ask-options-head {
    margin-top: 8px;
    font-family: var(--mono);
    font-size: 10.5px;
    color: var(--text-2);
    text-transform: uppercase;
    letter-spacing: 0.03em;
  }

  .ask-options {
    list-style: none;
    margin: 4px 0 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 5px;
  }

  .ask-options li {
    padding: 6px 8px;
    border-radius: 7px;
    border: 1px solid var(--border);
    background: var(--surface);
  }

  .ask-options li.recommended {
    border-color: rgba(211, 96, 47, 0.45);
    background: var(--surface-2);
  }

  .ask-opt-row {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: 5px;
  }

  .ask-opt-num {
    font-family: var(--mono);
    font-size: 11px;
    color: var(--text-2);
    flex-shrink: 0;
  }

  .ask-opt-label {
    font-weight: 580;
    color: var(--text);
  }

  .ask-rec-pill {
    font-family: var(--mono);
    font-size: 10px;
    font-weight: 600;
    padding: 1px 6px;
    border-radius: 999px;
    border: 1px solid rgba(211, 96, 47, 0.5);
    background: rgba(211, 96, 47, 0.16);
    color: var(--wait-text);
  }

  .ask-opt-consequence {
    margin-top: 2px;
    font-size: 11.5px;
    color: var(--text-2);
  }

  .ask-why {
    margin-top: 6px;
    font-size: 11.5px;
    color: var(--text-2);
  }

  .ask-open-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    min-height: 44px;
    padding: 8px 11px;
    border: 1px solid rgba(211, 96, 47, 0.55);
    border-radius: 8px;
    background: rgba(211, 96, 47, 0.18);
    color: var(--wait-text);
    font: 600 12px var(--sans);
    cursor: pointer;
    flex-shrink: 0;
  }

  .ask-open-btn:disabled { opacity: 0.6; cursor: default; }

  .ask-banner-meta {
    font-family: var(--mono);
    font-size: 10.5px;
    color: var(--wait);
    margin-bottom: 3px;
  }

  .quiet-ask, .change-card, .children-card {
    min-width: 0;
    padding: 10px 12px;
    border: 1px solid var(--border-dim);
    border-radius: 11px;
    background: var(--surface);
  }

  .quiet-ask {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    overflow-wrap: anywhere;
  }

  .quiet-ask-rich {
    flex-direction: column;
    align-items: stretch;
  }

  .quiet-ask-body {
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .quiet-tag { color: var(--text-2); font: 500 11px var(--mono); }
  .quiet-question { margin-top: 4px; font-size: 12px; }

  .outline-action {
    display: inline-flex;
    align-items: center;
    min-height: 44px;
    padding: 8px 11px;
    border: 1px solid var(--border);
    border-radius: 8px;
    background: transparent;
    color: var(--text);
    font: 550 12px var(--sans);
    text-decoration: none;
    cursor: pointer;
    flex-shrink: 0;
  }

  .outline-action:disabled { opacity: 0.6; cursor: default; }

  .note-box {
    display: flex;
    flex-direction: column;
  }

  .note-trigger {
    align-self: flex-start;
    color: var(--text-2);
  }

  .note-form {
    display: grid;
    gap: 8px;
    padding: 10px;
    border: 1px solid var(--border);
    border-radius: 10px;
    background: var(--surface);
  }

  .note-form textarea {
    width: 100%;
    min-height: 54px;
    padding: 8px 10px;
    border: 1px solid var(--border);
    border-radius: 8px;
    background: var(--surface-2);
    color: var(--text);
    font: 500 13px var(--sans);
    resize: vertical;
  }

  .note-actions {
    display: flex;
    justify-content: flex-end;
    gap: 8px;
  }

  .note-send {
    border-color: rgba(211, 96, 47, 0.55);
    background: rgba(211, 96, 47, 0.16);
    color: var(--wait-text);
  }

  .children-card {
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .children-head {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: 8px;
  }

  .children-head h3 {
    margin: 0;
    font-size: 13px;
    font-weight: 600;
  }

  .children-progress {
    font: 500 11px var(--mono);
    color: var(--text-2);
  }

  .child-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 5px;
  }

  .child-row {
    width: 100%;
    min-height: 44px;
    padding: 7px 9px;
    border: 1px solid var(--border);
    border-radius: 8px;
    background: var(--surface-2);
    color: var(--text);
    display: flex;
    align-items: center;
    gap: 8px;
    text-align: left;
    cursor: pointer;
  }

  .child-row.child-done {
    opacity: 0.72;
  }

  .child-main {
    min-width: 0;
    flex: 1;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }

  .child-top {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: 6px;
  }

  .child-id {
    font: 500 11px var(--mono);
    color: var(--text-2);
    white-space: nowrap;
  }

  .child-stage {
    font: 500 10.5px var(--mono);
    color: var(--muted);
    white-space: nowrap;
  }

  .child-title {
    font: 550 12.5px/1.3 var(--sans);
    color: var(--text);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .child-chevron {
    color: var(--muted);
    font-size: 15px;
    flex-shrink: 0;
  }

  .change-card {
    display: flex;
    flex-direction: column;
    gap: 10px;
  }

  .change-card h3 { margin: 0; font-size: 13px; font-weight: 600; }

  .change-meta {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 6px;
  }

  .gate-pill, .expert-pill, .landing-pill {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    padding: 3px 8px;
    border-radius: 999px;
    border: 1px solid var(--border);
    font: 600 11px var(--mono);
    line-height: 1.25;
  }

  .landing-pill {
    border-radius: 6px;
  }

  .gate-pass, .expert-match, .landing-pass {
    border-color: rgba(76, 195, 138, 0.5);
    background: rgba(76, 195, 138, 0.14);
    color: var(--text);
  }

  .gate-stale, .expert-stale {
    border-color: rgba(211, 96, 47, 0.5);
    background: rgba(211, 96, 47, 0.16);
    color: var(--wait-text);
  }

  .gate-fail, .landing-fail, .expert-findings {
    border-color: rgba(229, 103, 90, 0.55);
    background: rgba(229, 103, 90, 0.16);
    color: var(--fault-text);
  }

  .expert-unknown, .landing-unknown {
    border-color: var(--border);
    background: var(--surface-2);
    color: var(--text-2);
  }

  .head-sha {
    font: 500 11px var(--mono);
    color: var(--text-2);
  }

  .commits-block {
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .commits-toggle {
    width: 100%;
    min-height: 44px;
    padding: 4px 0;
    border: 0;
    background: transparent;
    color: var(--text);
    font: 600 12.5px var(--sans);
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    cursor: pointer;
    text-align: left;
  }

  .commits-caret {
    font-family: var(--mono);
    font-size: 11px;
    color: var(--muted);
  }

  .commit-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 4px;
  }

  .commit-list li {
    display: flex;
    align-items: baseline;
    gap: 7px;
    padding: 5px 7px;
    border-radius: 7px;
    background: var(--surface-2);
    font-size: 11.5px;
    line-height: 1.35;
  }

  .commit-sha {
    font: 500 11px var(--mono);
    color: var(--text-2);
    flex-shrink: 0;
  }

  .commit-subject {
    color: var(--text);
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .links-block {
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .link-chips {
    display: flex;
    flex-wrap: wrap;
    gap: 6px;
  }

  .link-chip {
    min-height: 44px;
    padding: 6px 10px;
    font-size: 11.5px;
    max-width: 100%;
    overflow-wrap: anywhere;
  }

  pre {
    margin: 0;
    padding: 7px 8px;
    max-height: 10rem;
    overflow: auto;
    border-radius: 7px;
    background: var(--surface-2);
    color: var(--text-2);
    font: 11px/1.5 var(--mono);
  }

  .detail-stage { font: 500 11px var(--mono); color: var(--text-2); }

  .flow, .evidence-region { display: flex; flex-direction: column; gap: 7px; min-width: 0; }

  .panes {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    gap: 7px;
    align-items: start;
  }

  .timeline-region { min-width: 0; }
  .region-head { margin: 4px 2px 6px; font-size: 13px; font-weight: 600; }

  .timeline {
    list-style: none;
    margin: 0;
    background: var(--surface);
    border: 1px solid var(--border-dim);
    border-radius: 11px;
    padding: 11px 12px;
    display: flex;
    flex-direction: column;
  }

  @media (min-width: 1260px) {
    .panes:has(.timeline-region):has(.evidence-region) { grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); gap: 12px; }
  }
</style>
