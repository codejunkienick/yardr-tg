import { type CrewRoster, RequestError, type TimerList } from "./api";

export type LinesIssue = "expired" | "offline";

export type CrewIssue = LinesIssue;

export interface ActivityOptions<T> {
  load: (signal: AbortSignal) => Promise<T>;
  /** Runs after each fresh answer, before readers see the next tick. */
  onData?: (data: T) => void;
  /** initData was refused: the owner stops every other read too. */
  onExpired: () => void;
  quietMs?: number;
  debounceMs?: number;
  maxWaitMs?: number;
}

/**
 * Lifecycle of one Lines read (Crew roster, timers). It reads only while shown: on entry,
 * manual refresh, resume and coalesced signals (events, reconnect), plus
 * one quiet revalidation after quietMs without a fresh read, because native
 * context readings change without an event. Hiding aborts the read and
 * clears every timer; a superseded or late answer is dropped. A transient
 * failure keeps the last roster as stale; a 403 clears it.
 */
export class ReadActivity<T> {
  data = $state<T>();
  loading = $state(false);
  issue = $state<LinesIssue>();
  updatedAt = $state<number>();

  readonly #o: Required<ActivityOptions<T>>;
  #visible = false;
  #expired = false;
  #generation = 0;
  #request: AbortController | undefined;
  #pending = false;
  #signalTimer: ReturnType<typeof setTimeout> | undefined;
  #signalDeadline = 0;
  #quietTimer: ReturnType<typeof setTimeout> | undefined;

  constructor(o: ActivityOptions<T>) {
    this.#o = {
      quietMs: 30_000,
      debounceMs: 350,
      maxWaitMs: 1_500,
      onData: () => {},
      ...o,
    };
  }

  get visible() {
    return this.#visible;
  }

  /** Enter (or resume) the view: reads once unless already shown. */
  show() {
    if (this.#visible || this.#expired) return;
    this.#visible = true;
    void this.#read(false);
  }

  hide() {
    this.#visible = false;
    this.#generation++;
    this.#request?.abort();
    this.#request = undefined;
    this.#pending = false;
    this.#clearTimers();
    this.loading = false;
  }

  refresh = () => this.#read(false);

  /** A relevant event or reconnect: coalesced, and deferred past an in-flight read. */
  signal() {
    if (!this.#visible || this.#expired) return;
    if (this.#request) {
      this.#pending = true;
      return;
    }
    const now = Date.now();
    if (!this.#signalDeadline) this.#signalDeadline = now + this.#o.maxWaitMs;
    clearTimeout(this.#signalTimer);
    this.#signalTimer = setTimeout(
      () => void this.#read(true),
      Math.max(0, Math.min(this.#o.debounceMs, this.#signalDeadline - now)),
    );
  }

  expire() {
    this.hide();
    this.#expired = true;
    this.data = undefined;
    this.updatedAt = undefined;
    this.issue = "expired";
  }

  #clearTimers() {
    clearTimeout(this.#signalTimer);
    this.#signalTimer = undefined;
    this.#signalDeadline = 0;
    clearTimeout(this.#quietTimer);
    this.#quietTimer = undefined;
  }

  async #read(quiet: boolean) {
    if (!this.#visible || this.#expired) return;
    this.#clearTimers();
    this.#pending = false;
    this.#request?.abort();
    const request = new AbortController();
    const generation = ++this.#generation;
    this.#request = request;
    if (!quiet) this.loading = true;
    try {
      const data = await this.#o.load(request.signal);
      if (generation !== this.#generation) return;
      this.data = data;
      this.#o.onData(data);
      this.updatedAt = Date.now();
      this.issue = undefined;
    } catch (err) {
      if (generation !== this.#generation) return;
      if (err instanceof RequestError && err.expired) {
        this.expire();
        this.#o.onExpired();
        return;
      }
      this.issue = "offline";
    } finally {
      if (generation === this.#generation) {
        this.#request = undefined;
        this.loading = false;
        if (this.#visible && !this.#expired) {
          if (this.#pending) this.signal();
          else
            this.#quietTimer = setTimeout(
              () => void this.#read(true),
              this.#o.quietMs,
            );
          this.#pending = false;
        }
      }
    }
  }
}

export class CrewActivity extends ReadActivity<CrewRoster> {
  get roster() {
    return this.data;
  }
}

/**
 * Timers read plus the view's selection: the member filter (by), the open
 * row and whether Crew sent the reader ("" or the member). A countdown that reaches
 * zero asks for one revalidation per (id, due); only an answer with a new
 * due, or without the row, asks again.
 */
export class TimersActivity extends ReadActivity<TimerList> {
  by = $state("");
  from = $state<string>();
  open = $state("");
  readonly #asked = new Set<string>();

  constructor(o: ActivityOptions<TimerList>) {
    super({
      ...o,
      onData: (list) => {
        const live = new Set(list.items.map((t) => `${t.id}|${t.due}`));
        for (const key of this.#asked)
          if (!live.has(key)) this.#asked.delete(key);
        if (this.open && !list.items.some((t) => t.id === this.open))
          this.open = "";
        o.onData?.(list);
      },
    });
  }

  get list() {
    return this.data;
  }

  /** Called on every clock tick with the shared now; asks once per (id, due). */
  due(now: number) {
    if (!this.visible) return;
    let ask = false;
    for (const t of this.data?.items ?? []) {
      const key = `${t.id}|${t.due}`;
      if (Date.parse(t.due) > now || this.#asked.has(key)) continue;
      this.#asked.add(key);
      ask = true;
    }
    if (ask) this.signal();
  }

  expire() {
    super.expire();
    this.#asked.clear();
    this.open = "";
  }
}
