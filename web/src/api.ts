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
type Tone = "idle" | "run" | "wait" | "fault";

export interface Home {
  yard: string;
  counts: Record<Filter | "blocking_asks", number>;
  parcels: Parcel[] | null;
  lines?: DepotLine[] | null;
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
  parked_move?: boolean;
  model?: string;
  remark?: string;
  expected?: string;
  since?: string;
  stage_dots: { total: number; current: number };
  filters: Record<Filter, boolean>;
}

export interface Detail {
  id: string;
  title: string;
  depot?: string;
  revision?: string;
  state: Tone;
  eta?: string;
  late?: string;
  asks:
    | { card_id: string; ask: number; asker?: string; question?: string }[]
    | null;
  stops: Stop[] | null;
  media?: MediaItem[];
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

export function miniAPI(initData: string) {
  async function request(
    path: string,
    options: RequestInit = {},
  ): Promise<Response> {
    const headers = new Headers(options.headers);
    headers.set("X-Telegram-Init-Data", initData);
    const response = await fetch(`/mini/api${path}`, {
      ...options,
      headers,
      redirect: "error",
    });
    if (!response.ok) throw new Error("Mini App request failed");
    return response;
  }

  return {
    async json<T>(path: string, options?: RequestInit): Promise<T> {
      return (await request(path, options)).json();
    },
    async media(
      bead: string,
      hash: string,
      signal: AbortSignal,
    ): Promise<Blob> {
      return (
        await request(
          `/media/${encodeURIComponent(bead)}/${encodeURIComponent(hash)}`,
          { signal },
        )
      ).blob();
    },
  };
}

export function formatDuration(seconds?: number) {
  if (!seconds || seconds < 0) return "";
  if (seconds < 60) return `${Math.floor(seconds)}s`;
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return `${minutes}m`;
  const hours = Math.floor(minutes / 60);
  const rest = minutes % 60;
  return rest ? `${hours}h ${rest}m` : `${hours}h`;
}
