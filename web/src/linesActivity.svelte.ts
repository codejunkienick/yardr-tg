import { type CrewRoster, RequestError } from "./api";

export type CrewIssue = "expired" | "offline";

export interface CrewActivityOptions {
  load: (signal: AbortSignal) => Promise<CrewRoster>;
  /** initData was refused: the owner stops every other read too. */
  onExpired: () => void;
  quietMs?: number;
  debounceMs?: number;
  maxWaitMs?: number;
}

/**
 * Lifecycle of the Crew roster read. It reads only while shown: on entry,
 * manual refresh, resume and coalesced signals (events, reconnect), plus
 * one quiet revalidation after quietMs without a fresh read, because native
 * context readings change without an event. Hiding aborts the read and
 * clears every timer; a superseded or late answer is dropped. A transient
 * failure keeps the last roster as stale; a 403 clears it.
 */
export class CrewActivity {
  roster = $state<CrewRoster>();
  loading = $state(false);
  issue = $state<CrewIssue>();
  updatedAt = $state<number>();

  readonly #o: Required<CrewActivityOptions>;
  #visible = false;
  #expired = false;
  #generation = 0;
  #request: AbortController | undefined;
  #pending = false;
  #signalTimer: ReturnType<typeof setTimeout> | undefined;
  #signalDeadline = 0;
  #quietTimer: ReturnType<typeof setTimeout> | undefined;

  constructor(o: CrewActivityOptions) {
    this.#o = { quietMs: 30_000, debounceMs: 350, maxWaitMs: 1_500, ...o };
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
    this.roster = undefined;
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
      const roster = await this.#o.load(request.signal);
      if (generation !== this.#generation) return;
      this.roster = roster;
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
