<script lang="ts">
  import { type CrewMember, type CrewRoster, crewPhase, formatDuration, type Translate } from "./api";

  interface Props {
    roster?: CrewRoster;
    loading: boolean;
    /** The shown roster is the last good one and a refresh failed. */
    stale: boolean;
    /** No roster could be read; the status banner explains why. */
    error: boolean;
    now: number;
    tr: Translate;
  }

  let { roster, loading, stale, error, now, tr }: Props = $props();
  const members = $derived(roster?.members ?? []);
  const live = $derived(members.filter((m) => m.state === "running").length);

  function since(at: string | undefined): number | undefined {
    const t = at ? Date.parse(at) : Number.NaN;
    return Number.isNaN(t) ? undefined : Math.max(0, Math.floor((now - t) / 1000));
  }

  function modelText(m: CrewMember): string {
    if (!m.model) return tr("mini.crew_model_unknown");
    return m.model_source === "live" ? m.model : tr("mini.crew_model_configured", { model: m.model });
  }

  function sampled(at: string | undefined): string {
    const age = since(at);
    if (age === undefined) return "";
    return age < 5 ? tr("mini.crew_sampled_now") : tr("mini.crew_sampled_ago", { age: formatDuration(age, tr) });
  }
</script>

<div class="crew-layout">
  {#if !roster}
    {#if loading || !error}
      <div class="empty-card" role="status">{tr("mini.loading")}</div>
    {/if}
  {:else}
    <section class="crew-card" aria-labelledby="crew-title">
      <header class="crew-head">
        <h2 id="crew-title">{tr("mini.crew")}</h2>
        <span class="crew-count">{members.length}</span>
        {#if stale}<span class="crew-stale">{tr("mini.crew_stale")}</span>{/if}
        <span class="crew-live">{tr("mini.crew_live", { count: live })}</span>
      </header>
      {#if roster.partial || roster.limited}
        <div class="crew-note" role="note">
          {#if roster.partial}<p>{tr("mini.crew_partial")}</p>{/if}
          {#if roster.limited}<p>{tr("mini.crew_limited", { count: members.length })}</p>{/if}
        </div>
      {/if}
      {#if !members.length}
        <p class="crew-empty" role="status">{tr("mini.crew_empty")}</p>
      {:else}
        <ul class="crew-rows">
          {#each members as m (m.name)}
            {@const phase = crewPhase(m)}
            {@const uptime = m.state === "running" ? formatDuration(since(m.started_at), tr) : ""}
            <li class="crew-row" data-crew={m.name}>
              <div class="crew-line">
                <span class="crew-name">{m.name}</span>
                <span class="crew-phase {phase.tone}"><i aria-hidden="true">{phase.glyph}</i>{tr(phase.key)}</span>
              </div>
              <div class="crew-line crew-sub">
                <span class="crew-model">{modelText(m)}{#if uptime}<span class="crew-uptime">{` · ${tr("mini.crew_uptime", { age: uptime })}`}</span>{/if}</span>
                {#if m.state !== "running"}
                  <span class="crew-muted">{tr("mini.crew_no_session")}</span>
                {:else if m.context_pct !== undefined}
                  <span class="crew-context">
                    <span class="crew-track" aria-hidden="true"
                      ><span class="crew-fill" class:hot={m.context_pct >= 80} style={`width:${Math.min(100, Math.max(0, m.context_pct))}%`}></span></span
                    >{tr("mini.crew_context", { pct: Math.round(m.context_pct) })}
                  </span>
                {:else}
                  <span class="crew-muted">{tr("mini.crew_context_unknown")}</span>
                {/if}
              </div>
              {#if m.state === "running" && m.context_pct !== undefined && m.context_at}
                <div class="crew-sample">{sampled(m.context_at)}</div>
              {/if}
            </li>
          {/each}
        </ul>
      {/if}
    </section>
  {/if}
</div>

<style>
  .crew-layout {
    display: flex;
    flex-direction: column;
    gap: 7px;
    min-width: 0;
    width: 100%;
    max-width: 720px;
  }

  .crew-card {
    background: var(--surface);
    border: 1px solid var(--border-dim);
    border-radius: 11px;
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .crew-head {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 4px 8px;
    padding: 12px 14px;
    border-bottom: 1px solid var(--border-dim);
  }

  .crew-head h2 {
    margin: 0;
    font-size: 15px;
    font-weight: 650;
  }

  .crew-count {
    font-family: var(--mono);
    font-size: 11.5px;
    color: var(--text-2);
    background: var(--surface-2);
    border: 1px solid var(--border);
    border-radius: 5px;
    padding: 1px 6px;
  }

  .crew-stale {
    font-size: 11.5px;
    color: var(--wait-text);
    border: 1px solid var(--wait-border);
    border-radius: 5px;
    padding: 1px 6px;
  }

  .crew-live {
    margin-left: auto;
    font-size: 12px;
    color: var(--muted);
  }

  .crew-note {
    padding: 8px 14px;
    border-bottom: 1px solid var(--border-dim);
    font-size: 12.5px;
    color: var(--wait-text);
  }

  .crew-note p, .crew-empty { margin: 0; }
  .crew-empty { padding: 14px; color: var(--muted); font-size: 13px; }

  .crew-rows {
    list-style: none;
    margin: 0;
    padding: 0;
  }

  .crew-row {
    display: flex;
    flex-direction: column;
    gap: 5px;
    padding: 12px 14px;
    min-height: 44px;
  }

  .crew-row + .crew-row { border-top: 1px solid var(--border-dim); }

  .crew-line {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 4px 12px;
    min-width: 0;
  }

  .crew-name {
    font-size: 14px;
    font-weight: 650;
    min-width: 0;
  }

  .crew-phase {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    font-size: 12.5px;
    font-weight: 600;
    color: var(--muted);
    margin-left: auto;
    text-align: right;
  }

  .crew-phase i { font-style: normal; font-size: 11px; line-height: 1; }
  .crew-phase.run { color: var(--run); }
  .crew-phase.wait { color: var(--wait-text); }
  .crew-phase.fault { color: var(--fault-text); }
  .crew-phase.idle { color: var(--text-2); }

  .crew-sub {
    font-size: 12.5px;
    color: var(--text-2);
  }

  .crew-model { min-width: 0; }
  .crew-uptime { font-variant-numeric: tabular-nums; }

  .crew-context {
    display: inline-flex;
    align-items: center;
    gap: 8px;
    margin-left: auto;
    font-variant-numeric: tabular-nums;
  }

  .crew-track {
    position: relative;
    width: 72px;
    height: 5px;
    border-radius: 99px;
    background: var(--surface-2);
    overflow: hidden;
    flex-shrink: 0;
  }

  .crew-fill {
    position: absolute;
    inset: 0 auto 0 0;
    border-radius: 99px;
    background: var(--accent);
  }

  .crew-fill.hot { background: var(--wait); }

  .crew-muted {
    margin-left: auto;
    color: var(--muted);
  }

  .crew-sample {
    text-align: right;
    font-family: var(--mono);
    font-size: 11px;
    color: var(--muted);
  }
</style>
