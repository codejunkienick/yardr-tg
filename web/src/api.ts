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
  state: Tone;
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
  children?: RelatedBead[];
  child_summary?: ChildSummary;
}

export interface Screen {
  session: string;
  stage: string;
  model: string;
  lines: string;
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
  | "hook";
export type InboxOrigin = "internal" | "external";
export type InboxSection = "mail" | "notifications" | "asks";
export type InboxFilter = "all" | "internal" | "external";
export type InboxMode = "simple" | "detailed";

export interface InboxItem {
  key: string;
  kind: InboxKind | string;
  origin: InboxOrigin | string;
  at: string;
  sender?: string;
  source?: string;
  title?: string;
  excerpt?: string;
  reply_to?: string;
  answered_preview?: string;
  as?: string;
  bead?: string;
  card_id?: string;
  default_at?: string;
  hidden?: boolean;
}

export interface InboxResponse {
  items: InboxItem[];
  unavailable: InboxSection[];
  limited: InboxSection[];
}

export function isExternalInboxItem(item: InboxItem): boolean {
  return (
    item.origin !== "internal" || item.kind === "peer" || item.kind === "hook"
  );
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
    async inbox(signal?: AbortSignal): Promise<InboxResponse> {
      return request("/inbox", { signal }, (response) => response.json());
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
        () => Promise.resolve(),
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
