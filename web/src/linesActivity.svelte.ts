import {
  type CrewRoster,
  type CrewScreen,
  RequestError,
  type TimerList,
} from "./api";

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
 * context readings change without an event. quietMs 0 disables that poll for
 * reads whose data only changes via events. Hiding aborts the read and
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
          else if (this.#o.quietMs > 0)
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
    // Schedules change only via events or expiry, never idly: no quiet poll.
    super({
      ...o,
      quietMs: 0,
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

/** ended: the line's session is gone or changed; unavailable: nothing could be read. */
export type LineIssue = "ended" | "unavailable";

export interface LineReaderOptions {
  load: (lineKey: string, signal: AbortSignal) => Promise<CrewScreen>;
  /** initData was refused: the owner stops every other read too. */
  onExpired: () => void;
  /** The line answered 404: the roster is worth reading again. */
  onEnded?: () => void;
  pollMs?: number;
}

/**
 * Read-only reader of one crew line's terminal, bound to the roster's line
 * key for one session generation. Opening reads one snapshot; Live polls
 * every pollMs while open and the page is visible, one request at a time.
 * Anything that changes the session (another member, close, a new roster
 * key, 404, a mismatched answer, expiry) aborts the read, turns Live off and
 * wipes the output, and a late answer for an older read is dropped. It has
 * no write path.
 */
export class LineReader {
  /** Roster name of the open member; "" when closed. */
  name = $state("");
  /** Line key being read; "" once its session ended. */
  key = $state("");
  /** The key whose session ended; it is never read again. */
  endedKey = $state("");
  screen = $state<CrewScreen>();
  capturedAt = $state<number>();
  /** Last failed read, kept beside an older screen. */
  failedAt = $state<number>();
  issue = $state<LineIssue>();
  live = $state(false);
  loading = $state(false);

  readonly #o: Required<LineReaderOptions>;
  #visible = true;
  #expired = false;
  #seq = 0;
  #request: AbortController | undefined;
  #timer: ReturnType<typeof setTimeout> | undefined;
  /** A read was cut by hiding; resume takes it again. */
  #cut = false;

  constructor(o: LineReaderOptions) {
    this.#o = { pollMs: 3_000, onEnded: () => {}, ...o };
  }

  /** Opens name's line by its roster key; the same open line is kept as is. */
  open(name: string, key: string) {
    if (this.#expired || !name || !key) return;
    if (name === this.name && (key === this.key || key === this.endedKey))
      return;
    this.#stop();
    this.#wipe();
    this.name = name;
    this.key = key;
    this.endedKey = "";
    if (this.#visible) void this.#read();
    else this.#cut = true;
  }

  close() {
    this.#stop();
    this.#wipe();
    this.name = "";
    this.key = "";
    this.endedKey = "";
  }

  refresh = () => {
    if (!this.#request) void this.#read();
  };

  setLive(on: boolean) {
    if (!this.key || this.#expired) return;
    this.live = on;
    if (!on) {
      clearTimeout(this.#timer);
      this.#timer = undefined;
    } else if (!this.#request) void this.#read();
  }

  /** The page was hidden: no read or timer survives; Live is kept. */
  pause() {
    this.#visible = false;
    if (this.#request) this.#cut = true;
    this.#stop();
  }

  resume() {
    if (this.#visible) return;
    this.#visible = true;
    if (this.live || this.#cut) void this.#read();
    this.#cut = false;
  }

  /** A fresh roster: a vanished member or a new line key ends the read. */
  sync(roster: CrewRoster) {
    if (!this.key) return;
    const m = roster.members.find((m) => m.name === this.name);
    if (m?.line_key !== this.key) this.#end();
  }

  expire() {
    this.#expired = true;
    this.close();
  }

  #stop() {
    this.#seq++;
    this.#request?.abort();
    this.#request = undefined;
    clearTimeout(this.#timer);
    this.#timer = undefined;
    this.loading = false;
  }

  #wipe() {
    this.live = false;
    this.screen = undefined;
    this.capturedAt = undefined;
    this.failedAt = undefined;
    this.issue = undefined;
    this.#cut = false;
  }

  #end() {
    this.#stop();
    this.#wipe();
    this.endedKey = this.key;
    this.key = "";
    this.issue = "ended";
  }

  async #read() {
    if (this.#expired || !this.key || !this.#visible || this.#request) return;
    clearTimeout(this.#timer);
    this.#timer = undefined;
    const seq = ++this.#seq;
    const key = this.key;
    const request = new AbortController();
    this.#request = request;
    this.loading = true;
    try {
      const screen = await this.#o.load(key, request.signal);
      if (seq !== this.#seq || key !== this.key) return;
      if (screen.line_key !== key) {
        this.#stop();
        this.#wipe();
        this.issue = "unavailable";
        this.failedAt = Date.now();
        return;
      }
      this.screen = screen;
      this.capturedAt = Date.now();
      this.failedAt = undefined;
      this.issue = undefined;
    } catch (err) {
      if (seq !== this.#seq || key !== this.key) return;
      if (err instanceof RequestError && err.expired) {
        this.expire();
        this.#o.onExpired();
        return;
      }
      if (err instanceof RequestError && err.status === 404) {
        this.#end();
        this.#o.onEnded();
        return;
      }
      this.failedAt = Date.now();
      if (!this.screen) this.issue = "unavailable";
    } finally {
      if (seq === this.#seq) {
        this.#request = undefined;
        this.loading = false;
        if (this.live && this.#visible && this.key)
          this.#timer = setTimeout(() => void this.#read(), this.#o.pollMs);
      }
    }
  }
}
