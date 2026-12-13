import {
  formatDuration,
  reasonExcerpt,
  type TimerList,
  type TimerRow,
  type Translate,
  timersSetBy,
} from "./api";

export interface When {
  /** Local clock time, to the minute (or second when exact). */
  time: string;
  day: string;
  zone: string;
  /** Same calendar day as now in the same zone. */
  today: boolean;
}

/** A due instant in the viewer's zone (or an explicit one, for tests). */
export function whenLocal(
  ms: number,
  now: number,
  lang: string,
  exact = false,
  timeZone?: string,
): When {
  const part = (at: number, o: Intl.DateTimeFormatOptions) =>
    new Intl.DateTimeFormat(lang, { timeZone, ...o }).formatToParts(at);
  const text = (parts: Intl.DateTimeFormatPart[]) =>
    parts.map((p) => p.value).join("");
  const clock: Intl.DateTimeFormatOptions = {
    hour: "2-digit",
    minute: "2-digit",
    hourCycle: "h23",
  };
  if (exact) clock.second = "2-digit";
  const dayOf = (at: number) =>
    text(part(at, { day: "numeric", month: "short" }));
  const zone =
    part(ms, { timeZoneName: "short" }).find((p) => p.type === "timeZoneName")
      ?.value ?? "";
  return {
    time: text(part(ms, clock)),
    day: dayOf(ms),
    zone,
    today: dayOf(ms) === dayOf(now),
  };
}

/** Whole seconds until due; 0 or less means due now. */
export const secondsLeft = (due: string, now: number) =>
  Math.ceil((Date.parse(due) - now) / 1000);

export function remainingText(due: string, now: number, tr: Translate): string {
  const left = secondsLeft(due, now);
  return left <= 0
    ? tr("mini.timers_due_now")
    : tr("mini.timers_in", { age: formatDuration(left, tr) });
}

/** The reason as shown in a row: never an invented summary. */
export function timerSummary(t: TimerRow, tr: Translate): string {
  if (t.reason_hidden) return tr("mini.timers_reason_hidden");
  return t.reason
    ? reasonExcerpt(t.reason) || tr("mini.timers_no_reason")
    : tr("mini.timers_no_reason");
}

export const timerTarget = (t: TimerRow, tr: Translate) =>
  !t.to_user && t.to === t.by ? tr("mini.timers_self") : t.to;

export function scheduleText(t: TimerRow, tr: Translate): string {
  return t.every
    ? tr("mini.timers_every", { span: t.every })
    : tr("mini.timers_once");
}

export function unlessText(t: TimerRow, tr: Translate): string {
  const u = t.unless;
  if (!u) return "";
  return u.drops_when === "reached_or_closed" && u.stage
    ? tr("mini.timers_unless_stage", { bead: u.bead, stage: u.stage })
    : tr("mini.timers_unless_closed", { bead: u.bead });
}

export type CountKind = "exact" | "lower" | "stale" | "none" | "unknown";

/**
 * Timers a member set. Incomplete data never reads as zero: a limited or
 * partial list is a lower bound, an unread one is unknown.
 */
export function countFor(
  list: TimerList | undefined,
  stale: boolean,
  name: string,
): { kind: CountKind; n: number } {
  if (!list) return { kind: "unknown", n: 0 };
  const n = timersSetBy(list, name);
  if (list.limited || list.partial) return { kind: n ? "lower" : "unknown", n };
  if (stale) return { kind: n ? "stale" : "unknown", n };
  return { kind: n ? "exact" : "none", n };
}

export function countText(
  c: { kind: CountKind; n: number },
  tr: Translate,
): string {
  switch (c.kind) {
    case "exact":
      return tr("mini.timers_count", { count: c.n });
    case "lower":
      return tr("mini.timers_count_lower", { count: c.n });
    case "stale":
      return tr("mini.timers_count_stale", { count: c.n });
    case "none":
      return tr("mini.timers_count_none");
    default:
      return tr("mini.timers_count_unknown");
  }
}
