<script lang="ts">
  import { type BeadAsk, type Detail, defaultCountdown, type Move, type Screen, type Translate } from "./api";
  import BeadActions from "./BeadActions.svelte";
  import KeptPages from "./KeptPages.svelte";
  import MediaGallery from "./MediaGallery.svelte";
  import StatusDot from "./StatusDot.svelte";
  import TimelineGap from "./TimelineGap.svelte";
  import TimelineStop from "./TimelineStop.svelte";
  import { webApp } from "./telegram";
  import { type StopRow, timelineRows } from "./timeline";

  let {
    detail,
    expired = false,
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
    expired?: boolean;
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
    const form = noteArea.form;
    const reveal = () => requestAnimationFrame(() => form?.scrollIntoView({ block: "center" }));
    reveal();
    noteArea.focus({ preventScroll: true });
    window.visualViewport?.addEventListener("resize", reveal);
    return () => window.visualViewport?.removeEventListener("resize", reveal);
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
    if (await addNote(noteText) && noteArea?.isConnected) {
      noteText = "";
      composingNote = false;
    }
  }
  const openAsks = $derived(detail.asks?.filter((item) => !item.default_at && !item.answered_at) ?? []);
  const pending = $derived(detail.asks?.filter((item) => item.default_at && !item.answered_at) ?? []);
  const recent = $derived(detail.asks?.filter((item) => item.answered_at &&
    now - Date.parse(item.answered_at) <= 72 * 60 * 60 * 1000) ?? []);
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
  const commitsOpen = $derived(commitsExpanded ?? !simple);
  const gateState = $derived.by(() => {
    const gate = detail.gate;
    if (!gate) return undefined;
    const sha = gate.sha?.slice(0, 7);
    if (!sha || (gate.status !== "pass" && gate.status !== "fail")) {
      return { kind: "unknown" as const, glyph: "?", label: tr("mini.gate_unknown"), line: gate.line };
    }
    if (gate.exact_head !== true) {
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
    if (rev.status === "match" && sha && rev.verdict === "accepted") {
      return {
        kind: "match" as const,
        glyph: "✓",
        label: tr("mini.expert_match", { verdict, sha }),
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
  {#if item.why}
    <div class="ask-why">{tr("mini.ask_why", { why: item.why })}</div>
  {/if}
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
    <ol class="ask-options" aria-label={tr("mini.ask_options")}>
      {#each item.options as opt (opt.number)}
        <li>
          <span class="ask-opt-num">{opt.number}</span>
          <div class="ask-opt-row">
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
{/snippet}

<div class="detail-head">
  <div class="detail-meta">
    {#if !openAsks.length || detail.state !== "wait"}<StatusDot tone={detail.state} {tr} />{/if}
    <span class="mono">{meta}</span>
    {#if detail.stage}<span class="detail-stage">{detail.stage}</span>{/if}
  </div>
  <h2>{detail.title || detail.id}</h2>
</div>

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

{#each openAsks as item (item.card_id)}
  <div class="ask-banner" class:ask-banner-weighty={item.weighty}>
    <div class="ask-banner-body">
      <div class="ask-banner-meta">
        <StatusDot reason="ask" />
        <span>{[tr("mini.needs_answer"), tr("mini.ask_label", { n: item.ask }), item.asker].filter(Boolean).join(" · ")}</span>
      </div>
      {#if item.question}<h3 class="ask-question">{item.question}</h3>{/if}
      {@render askPreview(item)}
    </div>
    {#if openAsks.length > 1}
      <button type="button" class="ask-open-btn telegram-action" disabled={openingAsk} onclick={() => openAsk(item.card_id)}>
        {tr(openingCardID === item.card_id ? "mini.opening_ask" : "mini.open_ask_num", { n: item.ask })}
      </button>
    {/if}
  </div>
{/each}

{#snippet defaultGroup(asks: BeadAsk[], scheduled: boolean)}
  {#if asks.length}
    <section class="defaults">
      <h3 class="region-head">{tr(scheduled ? "mini.pending_defaults" : "mini.recent_defaults")}</h3>
      {#each asks as item (item.card_id)}
        {@const countdown = scheduled && item.default_at ? defaultCountdown(item.default_at, now, lang) : ""}
        <div class="quiet-ask" class:ask-banner-weighty={scheduled && item.weighty}>
          <div class="quiet-tag">
            {tr(scheduled ? "mini.will_default" : "mini.taken_default")}
            {#if countdown}<strong>{countdown}</strong>{/if}
          </div>
          {#if item.question}<div class="quiet-question">{item.question}</div>{/if}
          {#if scheduled}{@render askPreview(item)}{/if}
          <button type="button" class="outline-action" disabled={openingAsk} onclick={() => openAsk(item.card_id)}>
            {tr(openingCardID === item.card_id ? "mini.opening_ask" : scheduled ? "mini.open_ask" : "mini.change_default")}
          </button>
        </div>
      {/each}
    </section>
  {/if}
{/snippet}

{@render defaultGroup(pending, true)}
{#if showActions}
  <BeadActions stage={detail.stage} revision={detail.revision ?? ""} hold={!!detail.hold} moves={detail.moves ?? []}
    canRelease={!!detail.can_release} busy={writing} submit={writeBead} {toggleHold} {cancelBead} {tr} />
{/if}

{@render defaultGroup(recent, false)}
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
            <span class="child-main">
              <span class="child-top">
                <StatusDot tone={child.state} {tr} />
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

{#if stops.length}
<section class="timeline-region" aria-label={tr("mini.timeline_heading")}>
  <h3 class="region-head">{tr("mini.timeline_heading")}</h3>
  <ol class="timeline">
    {#snippet stopItem(row: StopRow)}
      <TimelineStop stop={row.stop} {tr} {reduceMotion} {onToggle} {loadScreen} {interruptSession}
        bead={detail.id} live={!!detail.working && !expired} last={row.index === stops.length - 1} />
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
{#if hasChangeCard || detail.media?.length || detail.pages?.length}
<section class="evidence-region" aria-label={tr("mini.evidence_heading")}>
{#if hasChangeCard || detail.pages?.length}
  <h3 class="region-head">{tr("mini.evidence_heading")}</h3>
{/if}
{#if detail.pages?.length}
  <section class="change-card kept-pages">
    <h3>{tr("mini.pages")}</h3>
    <KeptPages pages={detail.pages} {tr} />
  </section>
{/if}
{#if hasChangeCard}
  <section class="change-card" aria-label={tr("mini.diff_summary")}>
    {#if expertState || landingState || gateState || detail.head_sha}
      <div class="change-meta">
        {#if detail.head_sha}<code class="head-sha">@{detail.head_sha}</code>{/if}
        {#if gateState}
          <span class={["gate-pill", `gate-${gateState.kind}`]}>
            <span aria-hidden="true">{gateState.glyph}</span> {gateState.label}
          </span>
          {#if gateState.line}<code>{gateState.line}</code>{/if}
        {/if}
        {#if expertState}
          <span class={["expert-pill", `expert-${expertState.kind}`]}>
            <span aria-hidden="true">{expertState.glyph}</span> {expertState.label}
          </span>
          {#if expertState.title}<code>{expertState.title}</code>{/if}
        {/if}
        {#if landingState}
          <span class={["landing-pill", `landing-${landingState.kind}`]}>
            <span aria-hidden="true">{landingState.glyph}</span> {landingState.label}
          </span>
          {#if landingState.line}<code>{landingState.line}</code>{/if}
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

<style>
  .detail-head, .ask-banner {
    display: grid;
    gap: 8px;
    overflow-wrap: anywhere;
  }
  .detail-head h2 {
    margin: 0;
    font-size: 1.5rem;
    line-height: 1.22;
    letter-spacing: -.025em;
  }
  @media (min-width: 821px) {
    .detail-head h2 { font-size: 1.75rem; }
  }
  .detail-meta, .ask-banner-meta, .ask-opt-row {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 4px 8px;
  }
  .detail-meta {
    color: var(--secondary);
    font-size: .875rem;
  }
  .detail-stage { font-weight: 600; }
  .ask-banner {
    padding: 16px;
    background: var(--wait-tint);
    border: 1px solid var(--wait-border);
    border-radius: 16px;
  }
  .ask-banner-meta {
    flex-wrap: nowrap;
    align-items: baseline;
    font-size: .875rem;
    font-weight: 650;
    color: var(--wait-text);
  }
  .ask-question {
    margin: 8px 0 0;
    font-size: 1.25rem;
    line-height: 1.3;
    letter-spacing: -.015em;
  }
  .ask-why { margin-top: 8px; color: var(--secondary); }
  .ask-banner-body { min-width: 0; }
  .ask-why, .ask-opt-consequence { max-width: 65ch; }
  .ask-banner.ask-banner-weighty, .quiet-ask.ask-banner-weighty { border-color: var(--fault); }
  .ask-weighty {
    margin-top: 12px;
    border-left: 3px solid var(--fault);
    padding-left: 12px;
  }
  .ask-weighty-title { color: var(--fault-text); font-weight: 650; }
  .ask-weight-lines { padding-left: 16px; margin: 4px 0 0; }
  .ask-options {
    list-style: none;
    margin: 0;
    padding: 0;
  }
  .ask-options li {
    border-top: 1px solid var(--wait-border);
    padding-top: 12px;
    margin-top: 12px;
    display: grid;
    grid-template-columns: auto minmax(0, 1fr);
    gap: 4px 12px;
  }
  .ask-opt-num {
    color: var(--wait-text);
    font-weight: 700;
    font-variant-numeric: tabular-nums;
  }
  .ask-opt-row { align-items: baseline; }
  .ask-opt-label { font-weight: 650; font-size: 1.0625rem; }
  .ask-rec-pill { color: var(--wait-text); font-size: .8125rem; font-weight: 650; }
  .ask-opt-consequence { grid-column: 2; }
  .defaults, .children-card, .change-card, .evidence-region, .note-form, .change-meta {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    gap: 12px;
  }
  .quiet-ask, .note-form, .change-card {
    padding: 16px;
    border: 1px solid var(--border);
    border-radius: 12px;
    background: var(--paper);
  }
  .quiet-tag, .children-head, .child-top, .commits-toggle {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    justify-content: space-between;
    gap: 4px 8px;
  }
  .quiet-tag { color: var(--secondary); font-size: .875rem; }
  .quiet-tag strong { color: var(--wait-text); }
  .quiet-question { margin-top: 4px; font-weight: 600; }
  .outline-action {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    min-width: var(--ctl);
    min-height: var(--ctl);
    max-width: 100%;
    padding: 8px 12px;
    border: 1px solid var(--border);
    border-radius: 8px;
    background: var(--paper);
    color: var(--accent);
    font: 600 .875rem/1.5 var(--sans);
    text-decoration: none;
    cursor: pointer;
  }
  .quiet-ask .outline-action { margin-top: 12px; }
  .note-form { background: var(--inset); }
  .note-form textarea {
    width: 100%;
    padding: 8px 12px;
    border: 1px solid var(--border-strong);
    border-radius: 8px;
    background: var(--paper);
    color: var(--main);
    font: 1rem/1.5 var(--sans);
    resize: vertical;
  }
  .note-actions, .link-chips {
    display: flex;
    flex-wrap: wrap;
    gap: 8px;
  }
  .note-actions { justify-content: flex-end; }
  .note-send:enabled { background: var(--btn); color: var(--accent-ink); }
  .outline-action:disabled { color: var(--secondary); cursor: default; }
  .children-head h3, .region-head { margin: 4px 0 0; font-size: 1.25rem; }
  .children-progress, .child-stage, code, pre {
    font: .875rem/1.5 var(--mono);
    color: var(--secondary);
    white-space: pre-wrap;
    overflow-wrap: anywhere;
  }
  .child-list, .timeline, .commit-list {
    margin: 0;
    padding: 0;
    list-style: none;
  }
  .child-row {
    width: 100%;
    padding: 12px 4px;
    display: flex;
    align-items: center;
    gap: 12px;
    border: 0;
    border-top: 1px solid var(--border);
    background: transparent;
    color: var(--main);
    font: 550 1rem/1.5 var(--sans);
    text-align: left;
    cursor: pointer;
  }
  .child-row:hover { background: var(--inset); }
  .child-top { justify-content: flex-start; margin-bottom: 4px; }
  .child-stage { margin-left: auto; }
  .child-main { flex: 1; min-width: 0; }
  .child-done, .child-chevron { color: var(--secondary); }
  .child-chevron { font-size: 1.25rem; }
  .timeline { margin-top: 8px; }
  .change-card h3 { margin: 0; font-size: 1rem; }
  .change-meta { gap: 4px; }
  .change-meta > span {
    margin-top: 8px;
    font-weight: 650;
    color: var(--secondary);
  }
  .change-meta :is(.gate-pass, .expert-match, .landing-pass) { color: var(--run-text); }
  .change-meta :is(.gate-stale, .expert-stale) { color: var(--wait-text); }
  .change-meta :is(.gate-fail, .landing-fail, .expert-findings) { color: var(--fault-text); }
  .commits-toggle {
    width: 100%;
    align-items: center;
    padding: 0;
    border: 0;
    border-top: 1px solid var(--border);
    color: var(--main);
    background: transparent;
    font: 600 1rem/1.5 var(--sans);
    cursor: pointer;
  }
  .commit-list li { display: flex; flex-wrap: wrap; gap: 4px 12px; margin-bottom: 8px; }
  .link-chips { margin-top: 8px; }
  pre {
    margin: 0;
    padding: 12px;
    border-radius: 8px;
    background: var(--inset);
  }
</style>
