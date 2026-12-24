export type Translate = (
  key: string,
  vars?: Record<string, string | number>,
) => string;

export interface Bootstrap {
  ok: boolean;
  lang: string;
  strings: Record<string, string>;
  yard: string;
  bot_username: string;
}

export type Filter = "in_transit" | "moving" | "your_turn" | "held";
export type SortMode = "attention" | "eta";
type Tone = "idle" | "run" | "wait" | "fault";

export interface QuotaSummary {
  provider: string;
  label: string;
  used_pct?: number;
  target_pct?: number;
  resets_at?: string;
  burned_by?: string[];
  exhausted?: boolean;
}

export interface Home {
  yard: string;
  counts: Record<Filter | "blocking_asks", number>;
  parcels: Parcel[] | null;
  lines?: DepotLine[] | null;
  quota?: QuotaSummary[] | null;
  compute?: { held: number; waiting: number };
  moves_unavailable?: boolean;
}

export type LineBadge = "paused" | "unrouted" | "waits" | "your_turn" | "held";

export interface LineBead {
  id: string;
  title: string;
  state: Tone;
  working?: boolean;
  held?: boolean;
  open_ask?: boolean;
}

export interface LineStage {
  route_name?: string;
  route_avoid?: string;
  route_prefer?: number;
  model_family?: string;
  route_model?: string;
  stage: string;
  flow?: string;
  group?: string;
  limit?: number;
  taken?: number;
  human?: boolean;
  open: number;
  badges?: LineBadge[] | null;
  beads: LineBead[] | null;
}

export interface LineBacklog {
  count: number;
  beads: LineBead[] | null;
}

export interface LineLanding {
  bead: string;
  title: string;
  landed_at: string;
}

export interface DepotLine {
  depot: string;
  seats: { taken: number; limit: number; capped: boolean };
  badges?: LineBadge[] | null;
  stages?: LineStage[] | null;
  backlog: LineBacklog;
  landings?: LineLanding[] | null;
}

export interface Parcel {
  id: string;
  title: string;
  depot?: string;
  stage: string;
  state: Tone;
  working?: boolean;
  held?: boolean;
  open_ask?: boolean;
  ask_number?: number;
  ask_count?: number;
  parked_move?: boolean;
  default_at?: string;
  model?: string;
  remark?: string;
  expected?: string;
  eta_rank?: number;
  since?: string;
  stage_dots: { total: number; current: number };
  filters: Record<Filter, boolean>;
}

export interface Move {
  kind: "done" | "advance";
  label: string;
  outcome?: string;
  to: string;
  note_required?: boolean;
  terminal?: boolean;
}

export interface AskOption {
  number: number;
  label: string;
  consequence?: string;
  recommended?: boolean;
}

export interface BeadAsk {
  card_id: string;
  ask: number;
  asker?: string;
  question?: string;
  options?: AskOption[];
  why?: string;
  weighty?: boolean;
  weight_lines?: string[];
  default_at?: string;
  answered_at?: string;
}

export interface BeadCommit {
  sha: string;
  subject: string;
}

export interface BeadLink {
  kind?: string;
  source?: string;
  url: string;
}

export interface BeadGate {
  status: "pass" | "fail";
  sha: string;
  line: string;
  exact_head: boolean;
}

export interface ExpertReview {
  status: "match" | "stale" | "unknown";
  verdict?: "accepted" | "findings";
  sha?: string;
  author?: string;
}

export interface LandingTest {
  status: "pass" | "fail" | "unknown";
  sha?: string;
  line?: string;
}

export interface RelatedBead {
  id: string;
  title: string;
  stage: string;
  status: string;
  state: Tone | "closed";
}

export interface ChildSummary {
  done_count: number;
  total_count: number;
}

export interface KeptPage {
  name: string;
  page_kind: "deck" | "board";
}

export interface Detail {
  id: string;
  title: string;
  depot?: string;
  stage?: string;
  status?: string;
  revision?: string;
  hold?: boolean;
  held_by?: string;
  working?: boolean;
  state: Tone | "closed";
  eta?: string;
  late?: string;
  asks: BeadAsk[] | null;
  moves?: Move[];
  can_release?: boolean;
  diff_stat?: string;
  forge_url?: string;
  head_sha?: string;
  commits?: BeadCommit[];
  links?: BeadLink[];
  gate?: BeadGate;
  expert_review?: ExpertReview;
  landing_test?: LandingTest;
  stops: Stop[] | null;
  media?: MediaItem[];
  pages?: KeptPage[];
  children?: RelatedBead[];
  child_summary?: ChildSummary;
}

export interface Screen {
  session: string;
  stage: string;
  model: string;
  lines: string;
}

/** A crew line's terminal tail from GET /api/crew/{line_key}/screen. */
export interface CrewScreen {
  line_key: string;
  lines: string;
  /** Withheld for credential-like text; lines is then empty. */
  hidden: boolean;
}

/** Checks a crew screen answer and fails closed on any other shape. */
export function parseCrewScreen(raw: unknown): CrewScreen {
  const r = raw as Partial<CrewScreen> | null;
  if (
    !r ||
    typeof r.line_key !== "string" ||
    typeof r.lines !== "string" ||
    typeof r.hidden !== "boolean" ||
    (r.hidden && r.lines !== "")
  )
    throw new Error("Invalid Mini App crew screen response");
  return { line_key: r.line_key, lines: r.lines, hidden: r.hidden };
}

export interface MediaItem {
  hash: string;
  name: string;
  type: string;
  bytes: number;
  note_seq: number;
  author: string;
  at: string;
}

export interface Stop {
  route_name?: string;
  stage: string;
  attempt: number;
  status: "completed" | "current" | "upcoming";
  tone: Tone | "done" | "upcoming";
  terminal?: boolean;
  model?: string;
  duration_sec?: number;
  outcome?: string;
  error?: string;
  notes?: { author?: string; text: string }[];
}

export type CrewState = "running" | "stopped" | "failed" | "unknown";
export type CrewStatus = "working" | "blocked" | "idle" | "unknown";

/** One allowlisted roster row from GET /api/crew. */
export interface CrewMember {
  name: string;
  enabled: boolean;
  state: CrewState;
  status?: CrewStatus;
  nudge_stalled?: boolean;
  login_screen?: boolean;
  login_led?: boolean;
  started_at?: string;
  model?: string;
  model_source?: "live" | "configured";
  context_pct?: number;
  context_at?: string;
  line_key?: string;
}

export interface CrewRoster {
  members: CrewMember[];
  limited: boolean;
  partial: boolean;
}

const crewStates = new Set(["running", "stopped", "failed"]);
const crewStatuses = new Set(["working", "blocked", "idle"]);
const optionalString = (v: unknown) => v === undefined || typeof v === "string";

/**
 * Checks a roster answer and fails closed: a malformed envelope throws, a
 * malformed row is dropped and marks the roster partial, and additive
 * states or statuses read as unknown.
 */
export function parseCrewRoster(raw: unknown): CrewRoster {
  const r = raw as Partial<CrewRoster> | null;
  if (!r || !Array.isArray(r.members) || typeof r.limited !== "boolean")
    throw new Error("Invalid Mini App crew response");
  let partial = r.partial === true;
  const members: CrewMember[] = [];
  const seen = new Set<string>();
  for (const m of r.members as Partial<CrewMember>[]) {
    const ok =
      m &&
      typeof m.name === "string" &&
      m.name !== "" &&
      !seen.has(m.name) &&
      typeof m.enabled === "boolean" &&
      typeof m.state === "string" &&
      [m.nudge_stalled, m.login_screen, m.login_led].every(
        (v) => v === undefined || typeof v === "boolean",
      ) &&
      [
        m.status,
        m.started_at,
        m.model,
        m.model_source,
        m.context_at,
        m.line_key,
      ].every(optionalString) &&
      (m.context_pct === undefined ||
        (Number.isFinite(m.context_pct) && m.context_pct >= 0));
    if (!ok) {
      partial = true;
      continue;
    }
    seen.add(m.name as string);
    const state = (
      crewStates.has(m.state as string) ? m.state : "unknown"
    ) as CrewState;
    const running = state === "running";
    members.push({
      name: m.name as string,
      enabled: m.enabled as boolean,
      state,
      status: running
        ? ((crewStatuses.has(m.status ?? "")
            ? m.status
            : "unknown") as CrewStatus)
        : undefined,
      started_at: running ? m.started_at : undefined,
      model: m.model || undefined,
      model_source: m.model
        ? m.model_source === "live"
          ? "live"
          : "configured"
        : undefined,
      context_pct: running && m.context_at ? m.context_pct : undefined,
      context_at:
        running && m.context_pct !== undefined ? m.context_at : undefined,
      line_key: running ? m.line_key : undefined,
      ...(running && m.nudge_stalled && { nudge_stalled: true }),
      ...(running && m.login_screen && { login_screen: true }),
      ...(running && m.login_led && { login_led: true }),
    });
  }
  return { members, limited: r.limited, partial };
}

/** One allowlisted live timer from GET /api/timers. */
export interface TimerRow {
  id: string;
  by: string;
  to: string;
  to_user: boolean;
  due: string;
  every?: string;
  ends?: string;
  unless?: {
    bead: string;
    stage?: string;
    drops_when: "closed" | "reached_or_closed";
  };
  reason?: string;
  reason_hidden?: boolean;
}

export interface TimerList {
  items: TimerRow[];
  limited: boolean;
  partial: boolean;
}

const validDate = (v: unknown) =>
  typeof v === "string" && !Number.isNaN(Date.parse(v));
const dropsWhen = new Set(["closed", "reached_or_closed"]);

/**
 * Checks a timers answer and fails closed: a malformed envelope throws, a
 * malformed or repeated row (an unreadable condition included) is dropped
 * and marks the list partial, never shown with the field blanked.
 */
export function parseTimers(raw: unknown): TimerList {
  const r = raw as Partial<TimerList> | null;
  if (!r || !Array.isArray(r.items) || typeof r.limited !== "boolean")
    throw new Error("Invalid Mini App timers response");
  let partial = r.partial === true;
  const items: TimerRow[] = [];
  const seen = new Set<string>();
  for (const t of r.items as Partial<TimerRow>[]) {
    const u = t?.unless;
    const ok =
      t &&
      [t.id, t.by, t.to].every((v) => typeof v === "string" && v !== "") &&
      !seen.has(t.id as string) &&
      typeof t.to_user === "boolean" &&
      validDate(t.due) &&
      (t.every === undefined || typeof t.every === "string") &&
      (t.ends === undefined || validDate(t.ends)) &&
      (t.reason === undefined || typeof t.reason === "string") &&
      (u === undefined ||
        (typeof u?.bead === "string" &&
          u.bead !== "" &&
          (u.stage === undefined || typeof u.stage === "string") &&
          dropsWhen.has(u.drops_when as string)));
    if (!ok) {
      partial = true;
      continue;
    }
    seen.add(t.id as string);
    items.push({
      id: t.id as string,
      by: t.by as string,
      to: t.to as string,
      to_user: t.to_user as boolean,
      due: t.due as string,
      every: t.every || undefined,
      ends: t.ends,
      unless: u && {
        bead: u.bead,
        stage: u.stage || undefined,
        drops_when: u.drops_when,
      },
      reason: t.reason || undefined,
      reason_hidden: t.reason_hidden === true,
    });
  }
  return { items, limited: r.limited, partial };
}

/** Timers set by a member: exact `by`, so a self-addressed timer counts once. */
export function timersSetBy(list: TimerList | undefined, name: string): number {
  return list?.items.filter((t) => t.by === name).length ?? 0;
}

/** First line of a reason, whitespace-folded and clipped for a row. */
export function reasonExcerpt(reason: string, max = 90): string {
  const text = reason.replace(/\s+/g, " ").trim();
  const chars = [...text];
  return chars.length > max ? `${chars.slice(0, max - 1).join("")}…` : text;
}

export type CrewTone = "run" | "wait" | "idle" | "fault" | "off";

/** What a row says about its line session: words, a glyph and a tone. */
export function crewPhase(m: CrewMember): {
  key: string;
  glyph: string;
  tone: CrewTone;
} {
  if (m.state === "running") {
    if (m.nudge_stalled)
      return { key: "mini.crew_stalled", glyph: "Ⅱ", tone: "fault" };
    if (m.login_led)
      return { key: "mini.crew_login_led", glyph: "◷", tone: "wait" };
    if (m.login_screen)
      return { key: "mini.crew_login", glyph: "!", tone: "fault" };
    switch (m.status) {
      case "working":
        return { key: "mini.crew_running", glyph: "▶", tone: "run" };
      case "blocked":
        return { key: "mini.crew_waiting", glyph: "⏸", tone: "wait" };
      case "idle":
        return { key: "mini.crew_idle", glyph: "◷", tone: "idle" };
      default:
        return { key: "mini.crew_running_unknown", glyph: "▷", tone: "run" };
    }
  }
  if (!m.enabled) return { key: "mini.crew_disabled", glyph: "⊘", tone: "off" };
  if (m.state === "failed")
    return { key: "mini.crew_failed", glyph: "✕", tone: "fault" };
  if (m.state === "stopped")
    return { key: "mini.crew_stopped", glyph: "■", tone: "off" };
  return { key: "mini.crew_unknown", glyph: "?", tone: "off" };
}

export interface EventTick {
  seq: number;
  kind: string;
  bead?: string;
}

export type InboxKind =
  | "ask"
  | "mail"
  | "reply"
  | "timer"
  | "peer"
  | "mention"
  | "note"
  | "hook"
  | "topic";
export type InboxOrigin = "internal" | "external";
export type InboxSection = "mail" | "sent" | "notifications" | "asks" | "hooks";
export type InboxScope = "mine" | "crew";
export type InboxFilter = "all" | "internal" | "external";
export type InboxHookStatus = "accepted" | "refused" | "blocked" | "unknown";

export interface InboxHookSource {
  key: string;
  source: string;
  status: InboxHookStatus | string;
  accepted_at?: string;
  refused_at?: string;
}

export interface InboxThread {
  title?: string;
  count?: number;
}

export interface InboxDelivery {
  key: string;
  at: string;
  kind: string;
  author?: string;
  state?: string;
  excerpt?: string;
}

// One projected mail of a two-way topic. seq and reply_to are decimal
// strings; reply_to names a message of the same topic only.
export interface InboxTopicMessage {
  pages?: KeptPage[];
  seq: string;
  at: string;
  from?: string;
  to?: string;
  from_a: boolean;
  origin: InboxOrigin | string;
  as?: string;
  excerpt?: string;
  hidden?: boolean;
  reply_to?: string;
  reply_unavailable?: boolean;
}

// A read-only conversation between two exact mail endpoints, oldest first.
export interface InboxTopic {
  a: string;
  b: string;
  count: number;
  clipped?: boolean;
  sent_unavailable?: boolean;
  messages: InboxTopicMessage[];
}

export interface InboxItem {
  pages?: KeptPage[];
  key: string;
  kind: InboxKind | string;
  origin: InboxOrigin | string;
  at: string;
  sender?: string;
  source?: string;
  title?: string;
  excerpt?: string;
  reply_to?: string;
  to?: string;
  answered_preview?: string;
  as?: string;
  bead?: string;
  card_id?: string;
  default_at?: string;
  hidden?: boolean;
  thread?: InboxThread;
  deliveries?: InboxDelivery[];
  receiver_key?: string;
  topic?: InboxTopic;
}

export interface InboxResponse {
  items: InboxItem[];
  sources?: InboxHookSource[];
  unavailable: InboxSection[];
  limited: InboxSection[];
}

export function normalizeHookStatus(status?: string): InboxHookStatus {
  switch (status) {
    case "accepted":
    case "refused":
    case "blocked":
      return status;
    default:
      return "unknown";
  }
}

export interface InboxSourcesSummary {
  count: number;
  blocked: number;
  refused: number;
  accepted: number;
  unknown: number;
  partial: boolean;
}

export function summarizeHookSources(
  sources?: InboxHookSource[],
  unavailable?: string[],
  limited?: string[],
  offline = false,
): InboxSourcesSummary {
  const list = Array.isArray(sources) ? sources : [];
  let blocked = 0;
  let refused = 0;
  let accepted = 0;
  let unknown = 0;
  for (const src of list) {
    switch (normalizeHookStatus(src?.status)) {
      case "blocked":
        blocked++;
        break;
      case "refused":
        refused++;
        break;
      case "accepted":
        accepted++;
        break;
      default:
        unknown++;
        break;
    }
  }
  const partial = Boolean(
    offline ||
      unavailable?.includes("hooks") ||
      unavailable?.includes("notifications") ||
      limited?.includes("hooks") ||
      limited?.includes("notifications"),
  );
  return {
    count: list.length,
    blocked,
    refused,
    accepted,
    unknown,
    partial,
  };
}

export function inboxSourceDisplayName(source: string, tr: Translate): string {
  switch (source) {
    case "forgejo":
      return tr("mini.inbox_source_forgejo");
    case "gh-webhook":
      return tr("mini.inbox_source_gh_webhook");
    case "homelab-alerts":
      return tr("mini.inbox_source_homelab_alerts");
    default:
      return source || tr("mini.inbox_kind_hook");
  }
}

export function inboxCheckStateLabel(
  state: string | undefined,
  tr: Translate,
): string {
  if (!state) return tr("mini.inbox_status_unknown");
  const parts = state.split("/").filter(Boolean);
  const keyFor = (token: string): string | undefined => {
    switch (token) {
      case "success":
      case "failure":
      case "neutral":
      case "cancelled":
      case "skipped":
      case "timed_out":
      case "action_required":
      case "stale":
      case "queued":
      case "in_progress":
      case "completed":
      case "waiting":
      case "requested":
      case "pending":
        return `mini.inbox_check_state_${token}`;
      case "unknown":
        return "mini.inbox_status_unknown";
      default:
        return undefined;
    }
  };
  if (parts.length === 2 && parts[0] === "completed") {
    const k = keyFor(parts[1]);
    if (k) return tr(k);
  }
  const mapped = parts
    .map((p) => {
      const k = keyFor(p);
      return k ? tr(k) : "";
    })
    .filter(Boolean);
  return mapped.length > 0
    ? mapped.join(" · ")
    : tr("mini.inbox_status_unknown");
}

export function inboxAlertStateLabel(
  state: string | undefined,
  tr: Translate,
): string {
  if (!state) return tr("mini.inbox_status_unknown");
  const match = /^([a-z_]+)(?:\s*\(([a-z_]+)\))?$/.exec(state.trim());
  if (!match) return tr("mini.inbox_status_unknown");
  const [, rawState, rawSeverity] = match;
  const stateLabel =
    rawState === "firing" || rawState === "resolved"
      ? tr(`mini.inbox_alert_state_${rawState}`)
      : tr("mini.inbox_status_unknown");
  if (!rawSeverity) return stateLabel;
  const sevLabel =
    rawSeverity === "info" ||
    rawSeverity === "warning" ||
    rawSeverity === "critical"
      ? tr(`mini.inbox_alert_severity_${rawSeverity}`)
      : "";
  return sevLabel ? `${stateLabel} · ${sevLabel}` : stateLabel;
}

export function inboxHookEventSummary(item: InboxItem, tr: Translate): string {
  const deliveries = Array.isArray(item.deliveries) ? item.deliveries : [];
  if (deliveries.length === 0) {
    return item.excerpt || tr("mini.inbox_hook_summary");
  }
  const latest = deliveries[deliveries.length - 1];
  if (item.source === "forgejo") {
    let reviews = 0;
    let comments = 0;
    for (const d of deliveries) {
      if (d.kind === "pull_request_review") reviews++;
      else if (d.kind === "issue_comment") comments++;
    }
    const total = item.thread?.count ?? deliveries.length;
    if (reviews > 0 && comments > 0) {
      return tr("mini.inbox_summary_reviews_comments", { reviews, comments });
    }
    if (reviews > 0 && comments === 0 && total === reviews) {
      return tr("mini.inbox_summary_reviews_only", { count: reviews });
    }
    if (comments > 0 && reviews === 0 && total === comments) {
      return tr("mini.inbox_summary_comments_only", { count: comments });
    }
    if (total > 1) {
      return tr("mini.inbox_deliveries_count", { count: total });
    }
  }
  if (latest.kind === "check_run") {
    const state = inboxCheckStateLabel(latest.state, tr);
    return [tr("mini.inbox_event_check_label"), state]
      .filter(Boolean)
      .join(" · ");
  }
  if (latest.kind === "alert") {
    const state = inboxAlertStateLabel(latest.state, tr);
    return [tr("mini.inbox_event_alert_label"), state]
      .filter(Boolean)
      .join(" · ");
  }
  if ((item.thread?.count ?? deliveries.length) > 1) {
    return tr("mini.inbox_deliveries_count", {
      count: item.thread?.count ?? deliveries.length,
    });
  }
  return latest.excerpt || item.excerpt || tr("mini.inbox_hook_summary");
}

export function isExternalInboxItem(item: InboxItem): boolean {
  return (
    item.origin !== "internal" || item.kind === "peer" || item.kind === "hook"
  );
}

// inboxTopicOf is item's topic when it is a well-formed one, so a malformed
// payload reads as a plain row instead of a broken transcript.
export function inboxTopicOf(item?: InboxItem): InboxTopic | undefined {
  const t = item?.kind === "topic" ? item.topic : undefined;
  if (
    !t ||
    typeof t.a !== "string" ||
    typeof t.b !== "string" ||
    !Array.isArray(t.messages) ||
    t.messages.length === 0 ||
    !t.messages.every(
      (m) =>
        m &&
        typeof m.seq === "string" &&
        /^[1-9][0-9]*$/.test(m.seq) &&
        typeof m.at === "string",
    )
  ) {
    return undefined;
  }
  return t;
}

// topicTrust is the newest inbound peer message's trust, the one a row
// shows: mapped as a user, or untrusted; undefined for a local topic.
export function topicTrust(topic: InboxTopic): { as?: string } | undefined {
  for (let i = topic.messages.length - 1; i >= 0; i--) {
    const m = topic.messages[i];
    if (m.origin === "external") return { as: m.as || undefined };
  }
  return undefined;
}

export function isEligibleLocalAsk(item: InboxItem): boolean {
  return (
    item.kind === "ask" &&
    item.origin === "internal" &&
    Boolean(item.bead?.trim()) &&
    Boolean(item.card_id?.trim()) &&
    !item.sender?.includes("@")
  );
}

export function filterInboxItems(
  items: InboxItem[],
  filter: InboxFilter,
): InboxItem[] {
  if (filter === "all") return items;
  const wantExternal = filter === "external";
  return items.filter((item) => isExternalInboxItem(item) === wantExternal);
}

export function inboxFilterCounts(
  items: InboxItem[],
): Record<InboxFilter, number> {
  let external = 0;
  for (const item of items) {
    if (isExternalInboxItem(item)) external++;
  }
  return {
    all: items.length,
    internal: items.length - external,
    external,
  };
}

// status is the HTTP status, or 0 when no response arrived (offline, timeout).
export class RequestError extends Error {
  constructor(readonly status: number) {
    super("Mini App request failed");
  }

  get expired() {
    return this.status === 403;
  }
}

const requestTimeoutMs = 10_000;
const eventConnectTimeoutMs = 15_000;
const eventIdleTimeoutMs = 65_000;
const maxEventBufferChars = 65_536;
const retryStatuses = new Set([0, 502, 503]);

export function defaultCountdown(at: string, now: number, lang: string) {
  const seconds = Math.ceil((Date.parse(at) - now) / 1000);
  if (!(seconds > 0)) return "";
  const relative = new Intl.RelativeTimeFormat(lang, { style: "short" });
  if (seconds >= 86400)
    return relative.format(Math.floor(seconds / 86400), "day");
  if (seconds >= 3600)
    return relative.format(Math.floor(seconds / 3600), "hour");
  if (seconds >= 60) return relative.format(Math.floor(seconds / 60), "minute");
  return relative.format(seconds, "second");
}

/** Parcels for a filter, in server attention order or by ETA (absent rank last, 0 first). */
export function visibleParcels(
  parcels: Parcel[] | null | undefined,
  filter: Filter,
  sort: SortMode,
): Parcel[] {
  const list = (parcels ?? []).filter((parcel) => parcel.filters?.[filter]);
  if (sort !== "eta") return list;
  const rank = (p: Parcel) => p.eta_rank ?? Number.MAX_SAFE_INTEGER;
  return [...list].sort((a, b) => rank(a) - rank(b));
}

export type ParcelKind =
  | "ask"
  | "held"
  | "default"
  | "working"
  | "parked"
  | "idle";

/** What a parcel is doing and why, as one explicit reason line. */
export function parcelStatus(
  parcel: Parcel,
  now: number,
  lang: string,
  tr: Translate,
): { kind: ParcelKind; reason: string } {
  const countdown = parcel.default_at
    ? defaultCountdown(parcel.default_at, now, lang)
    : "";
  const dflt = parcel.default_at
    ? [tr("mini.will_default"), countdown].filter(Boolean).join(" · ")
    : "";
  if (parcel.open_ask) {
    const n = parcel.ask_number;
    const more = (parcel.ask_count ?? 0) - 1;
    const ask = !n
      ? ""
      : more > 0
        ? tr("mini.ask_label_more", { n, more })
        : tr("mini.ask_label", { n });
    return {
      kind: "ask",
      reason: [tr("mini.needs_answer"), ask].filter(Boolean).join(" · "),
    };
  }
  if (parcel.held) {
    const why = parcel.remark;
    const held = !why
      ? tr("mini.status_held")
      : why.toLowerCase().startsWith("held")
        ? why
        : tr("mini.held_prefix", { reason: why });
    return { kind: "held", reason: [held, dflt].filter(Boolean).join(" · ") };
  }
  if (parcel.default_at) return { kind: "default", reason: dflt };
  if (parcel.working) {
    return {
      kind: "working",
      reason: [tr("mini.status_running"), parcel.model]
        .filter(Boolean)
        .join(" · "),
    };
  }
  if (parcel.parked_move) {
    return { kind: "parked", reason: tr("mini.ready_to_move") };
  }
  return { kind: "idle", reason: parcel.remark || tr("mini.waiting") };
}

// apiBase is the mount point the shell was served from: the server answers
// <basePath> and <basePath>/ with this bundle, so the API lives at
// <basePath>/api whatever the configured base_path is.
function apiBase(): string {
  return `${window.location.pathname.replace(/\/+$/, "")}/api`;
}

export function miniAPI(initData: string) {
  async function request<T>(
    path: string,
    options: RequestInit = {},
    read: (response: Response) => Promise<T>,
  ): Promise<T> {
    const headers = new Headers(options.headers);
    headers.set("X-Telegram-Init-Data", initData);
    const retryable = (options.method ?? "GET") === "GET";
    for (let attempt = 0; ; attempt++) {
      const timeout = AbortSignal.timeout(requestTimeoutMs);
      const signal = options.signal
        ? AbortSignal.any([options.signal, timeout])
        : timeout;
      let error: RequestError;
      try {
        const response = await fetch(`${apiBase()}${path}`, {
          ...options,
          headers,
          signal,
          redirect: "error",
        });
        if (!response.ok) {
          error = new RequestError(response.status);
        } else {
          // A drop after the headers surfaces as a body-read failure: read
          // inside the retry loop so GET retries once and POSTs fail as 0.
          try {
            return await read(response);
          } catch (err) {
            if (options.signal?.aborted) throw err;
            error = new RequestError(0);
          }
        }
      } catch (err) {
        if (options.signal?.aborted) throw err;
        error = new RequestError(0);
      }
      if (attempt > 0 || !retryable || !retryStatuses.has(error.status))
        throw error;
    }
  }

  return {
    async json<T>(path: string, options?: RequestInit): Promise<T> {
      return request(path, options, (response) => response.json());
    },
    async inbox(
      signal?: AbortSignal,
      scope: InboxScope = "mine",
    ): Promise<InboxResponse> {
      return request(`/inbox?scope=${scope}`, { signal }, (response) =>
        response.json(),
      );
    },
    async crew(signal: AbortSignal): Promise<CrewRoster> {
      return request("/crew", { signal }, async (response) =>
        parseCrewRoster(await response.json()),
      );
    },
    async timers(signal: AbortSignal): Promise<TimerList> {
      return request("/timers", { signal }, async (response) =>
        parseTimers(await response.json()),
      );
    },
    async crewScreen(
      lineKey: string,
      signal: AbortSignal,
    ): Promise<CrewScreen> {
      if (!lineKey) throw new RequestError(404);
      return request(
        `/crew/${encodeURIComponent(lineKey)}/screen`,
        { signal },
        async (response) => parseCrewScreen(await response.json()),
      );
    },
    async media(
      bead: string,
      hash: string,
      signal: AbortSignal,
    ): Promise<Blob> {
      return request(
        `/media/${encodeURIComponent(bead)}/${encodeURIComponent(hash)}`,
        { signal },
        (response) => response.blob(),
      );
    },
    async screen(bead: string, signal: AbortSignal): Promise<Screen> {
      return request(
        `/beads/${encodeURIComponent(bead)}/screen`,
        { signal },
        (response) => response.json(),
      );
    },
    async interrupt(bead: string): Promise<void> {
      await request(
        `/beads/${encodeURIComponent(bead)}/interrupt`,
        { method: "POST" },
        async (response) => {
          const result = await response.json();
          if (result?.ok !== true)
            throw new Error("Invalid interrupt response");
        },
      );
    },
    async events(
      onTick: (tick: EventTick) => void,
      signal: AbortSignal,
      onOpen?: () => void,
    ): Promise<void> {
      if (signal.aborted) return;
      const conn = new AbortController();
      const onAbort = () => conn.abort();
      signal.addEventListener("abort", onAbort, { once: true });

      let watchdog: ReturnType<typeof setTimeout> | undefined;
      const armWatchdog = (ms: number) => {
        clearTimeout(watchdog);
        watchdog = setTimeout(() => conn.abort(), ms);
      };
      armWatchdog(eventConnectTimeoutMs);

      const headers = new Headers();
      headers.set("X-Telegram-Init-Data", initData);
      headers.set("Accept", "text/event-stream");

      let reader: ReadableStreamDefaultReader<Uint8Array> | undefined;
      try {
        let response: Response;
        try {
          response = await fetch(`${apiBase()}/events`, {
            headers,
            signal: conn.signal,
            redirect: "error",
            cache: "no-store",
          });
        } catch {
          if (signal.aborted) return;
          throw new RequestError(0);
        }
        if (!response.ok) throw new RequestError(response.status);
        const contentType = response.headers.get("content-type") ?? "";
        if (
          !response.body ||
          !contentType.toLowerCase().startsWith("text/event-stream")
        ) {
          throw new RequestError(0);
        }

        armWatchdog(eventIdleTimeoutMs);
        onOpen?.();

        reader = response.body.getReader();
        const decoder = new TextDecoder();
        let buffer = "";
        while (!conn.signal.aborted) {
          const { done, value } = await reader.read();
          if (done) break;
          armWatchdog(eventIdleTimeoutMs);
          buffer += decoder.decode(value, { stream: true });
          if (buffer.length > maxEventBufferChars) throw new RequestError(0);
          const lines = buffer.split(/\r?\n/);
          buffer = lines.pop() ?? "";
          for (const line of lines) {
            if (!line.startsWith("data:")) continue;
            const raw = line.slice("data:".length).trim();
            if (!raw) continue;
            try {
              const parsed = JSON.parse(raw) as Partial<EventTick>;
              if (
                typeof parsed?.seq === "number" &&
                typeof parsed?.kind === "string"
              ) {
                onTick({
                  seq: parsed.seq,
                  kind: parsed.kind,
                  bead:
                    typeof parsed.bead === "string" ? parsed.bead : undefined,
                });
              }
            } catch {
              // Ignore malformed frames forward-compatibly.
            }
          }
        }
      } catch (err) {
        if (signal.aborted) return;
        if (err instanceof RequestError) throw err;
        throw new RequestError(0);
      } finally {
        clearTimeout(watchdog);
        signal.removeEventListener("abort", onAbort);
        if (reader) {
          await reader.cancel().catch(() => {});
          reader.releaseLock();
        }
      }
    },
  };
}

export function quotaTone(q: QuotaSummary): "fault" | "wait" | "idle" {
  if (q.exhausted || (q.used_pct !== undefined && q.used_pct >= 100))
    return "fault";
  if (
    q.used_pct !== undefined &&
    ((q.target_pct !== undefined && q.used_pct >= q.target_pct - 5) ||
      q.used_pct >= 80)
  ) {
    return "wait";
  }
  return "idle";
}

export function quotaShouldAutoExpand(quota: QuotaSummary[]): boolean {
  return quota.some(
    (q) => quotaTone(q) !== "idle" || (q.burned_by?.length ?? 0) > 0,
  );
}

export function formatDuration(seconds?: number, tr?: Translate) {
  if (!seconds || seconds < 0) return "";
  if (seconds < 60) {
    const s = Math.floor(seconds);
    return tr ? tr("mini.duration_seconds", { s }) : `${s}s`;
  }
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) {
    return tr ? tr("mini.duration_minutes", { m: minutes }) : `${minutes}m`;
  }
  const hours = Math.floor(minutes / 60);
  const rest = minutes % 60;
  if (rest) {
    return tr
      ? tr("mini.duration_hours_minutes", { h: hours, m: rest })
      : `${hours}h ${rest}m`;
  }
  return tr ? tr("mini.duration_hours", { h: hours }) : `${hours}h`;
}
