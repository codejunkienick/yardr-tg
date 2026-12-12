import {
  type Bootstrap,
  type Detail,
  type EventTick,
  type Filter,
  formatDuration,
  type Home,
  type Move,
  miniAPI,
  RequestError,
  type SortMode,
  type Translate,
} from "./api";
import { haptic, parseStartBead, webApp } from "./telegram";

export type Tab = "parcels" | "lines";
// expired: initData was refused (403), reopening the Mini App is the only fix.
// offline: transient failure, Retry may work. Loaded content is kept either way.
export type Issue = "expired" | "offline";

export interface ToastAction {
  label: string;
  run: () => void;
}

const issueOf = (err: unknown): Issue =>
  err instanceof RequestError && err.expired ? "expired" : "offline";

const eventBackoffMinMs = 1_000;
const eventBackoffMaxMs = 30_000;
const eventHealthyMs = 5_000;
const eventDebounceMs = 350;
const eventMaxWaitMs = 1_500;

// Chat/crew/mail chatter that never alters Mini App parcel or line projections.
const ignoredEventKinds = new Set([
  "hook",
  "inbox_read",
  "inbox_shown",
  "replied",
  "mail",
  "peer_message_sent",
  "peer_message_failed",
  "crew_usage",
  "crew_status",
  "crew_started",
  "crew_stopped",
  "crew_rotation_asked",
  "crew_context_asked",
  "crew_restart_requested",
  "crew_switch_requested",
  "handoff",
  "nudge_held",
]);

export class MiniState {
  readonly initData = webApp?.initData ?? "";
  readonly api = miniAPI(this.initData);

  bootstrap = $state<Bootstrap>();
  launchError = $state(false);
  tab = $state<Tab>("parcels");
  filter = $state<Filter>("in_transit");
  sort = $state<SortMode>("attention");
  home = $state<Home>();
  homeLoading = $state(false);
  homeUpdatedAt = $state<number>();
  homeIssue = $state<Issue>();
  detail = $state<Detail>();
  detailID = $state("");
  detailStack = $state<string[]>([]);
  detailLoading = $state(false);
  detailUpdatedAt = $state<number>();
  detailIssue = $state<Issue>();
  mediaIndex = $state<number>();
  mediaCompare = $state<[number, number]>();
  mediaNoteOpen = $state(false);
  linesBacklog = $state<Record<string, boolean>>({});
  openingCardID = $state("");
  writing = $state(false);
  now = $state(Date.now());
  toast = $state("");
  toastAction = $state<ToastAction>();

  #toastTimer: ReturnType<typeof setTimeout> | undefined;
  #homeRequest: AbortController | undefined;
  #detailRequest: AbortController | undefined;
  #eventsAbort: AbortController | undefined;
  #reconnectTimer: ReturnType<typeof setTimeout> | undefined;
  #homeRefreshTimer: ReturnType<typeof setTimeout> | undefined;
  #detailRefreshTimer: ReturnType<typeof setTimeout> | undefined;
  #homeRefreshDeadline = 0;
  #detailRefreshDeadline = 0;
  #eventsBackoff = eventBackoffMinMs;
  #eventsExpired = false;
  #homeStale = false;
  #stopped = false;

  readonly tr: Translate = (key, vars) => {
    let text = this.bootstrap?.strings?.[key] || key;
    for (const [name, value] of Object.entries(vars ?? {})) {
      text = text.replaceAll(`{${name}}`, () => String(value));
    }
    return text;
  };

  openingAsk = $derived(this.openingCardID !== "");
  openAsks = $derived(
    this.detail?.asks?.filter((ask) => !ask.default_at && !ask.answered_at) ??
      [],
  );
  firstAsk = $derived(this.openAsks[0]);
  lang = $derived(this.bootstrap?.lang || "en");
  eta = $derived(
    this.detail?.eta
      ? this.tr("mini.eta", { value: this.detail.eta })
      : this.detail?.late,
  );
  yardMeta = $derived(
    this.home
      ? [
          this.home.yard || this.bootstrap?.yard,
          this.tr("mini.active_count", {
            count: this.home.counts?.in_transit ?? 0,
          }),
        ]
          .filter(Boolean)
          .join(" · ")
      : "",
  );
  title = $derived(
    this.tr(this.tab === "parcels" ? "mini.parcels" : "mini.lines"),
  );
  backLabel = $derived(
    this.detailStack.at(-1) ||
      this.tr(this.tab === "lines" ? "mini.back_lines" : "mini.back_parcels"),
  );
  issue = $derived(this.detailID ? this.detailIssue : this.homeIssue);
  hasContent = $derived(Boolean(this.detailID ? this.detail : this.home));
  loading = $derived(this.detailID ? this.detailLoading : this.homeLoading);
  updatedLabel = $derived.by(() => {
    const at = this.detailID ? this.detailUpdatedAt : this.homeUpdatedAt;
    if (!at) return "";
    const seconds = Math.max(0, Math.floor((this.now - at) / 1000));
    if (seconds < 5) return this.tr("mini.updated_now");
    return this.tr("mini.updated_ago", {
      age: formatDuration(seconds, this.tr),
    });
  });

  // Starts the clock, visibility watcher and bootstrap; returns the teardown.
  run(): () => void {
    this.#stopped = false;
    const launch = new AbortController();
    const clock = setInterval(() => {
      if (!document.hidden) this.now = Date.now();
    }, 1000);
    const onVisibility = () => this.#onVisibilityChange();
    document.addEventListener("visibilitychange", onVisibility);
    if (this.initData) void this.#start(launch.signal);
    return () => {
      this.#stopped = true;
      document.removeEventListener("visibilitychange", onVisibility);
      launch.abort();
      this.#stopEvents();
      this.#clearRefreshTimers();
      this.#homeRequest?.abort();
      this.#detailRequest?.abort();
      clearTimeout(this.#toastTimer);
      clearInterval(clock);
    };
  }

  async #start(signal: AbortSignal) {
    try {
      const result = await this.api.json<Bootstrap>("/bootstrap", { signal });
      if (signal.aborted) return;
      if (result?.ok !== true) throw new Error("Invalid Mini App bootstrap");
      this.bootstrap = result;
      if (result.lang) document.documentElement.lang = result.lang;
      if (result.strings?.["mini.title"])
        document.title = result.strings["mini.title"];
      const startBead = parseStartBead();
      if (startBead) {
        void this.loadHome();
        await this.#loadDetail(startBead, false);
      } else {
        await this.loadHome();
      }
      if (!signal.aborted) this.#startEvents();
    } catch {
      if (!signal.aborted) this.launchError = true;
    }
  }

  #onVisibilityChange() {
    if (this.#stopped) return;
    if (document.hidden) {
      this.#stopEvents();
      this.#clearRefreshTimers();
      return;
    }
    this.now = Date.now();
    if (!this.bootstrap || this.#eventsExpired) return;
    this.#eventsBackoff = eventBackoffMinMs;
    if (this.detailID) {
      this.#homeStale = true;
      void this.#loadDetail(this.detailID, true);
    } else {
      void this.loadHome();
    }
    this.#startEvents();
  }

  #startEvents() {
    if (
      this.#stopped ||
      this.#eventsExpired ||
      !this.bootstrap ||
      document.hidden ||
      this.#eventsAbort
    ) {
      return;
    }
    clearTimeout(this.#reconnectTimer);
    this.#reconnectTimer = undefined;
    const ctrl = new AbortController();
    this.#eventsAbort = ctrl;
    void this.#streamLoop(ctrl);
  }

  #stopEvents() {
    clearTimeout(this.#reconnectTimer);
    this.#reconnectTimer = undefined;
    this.#eventsAbort?.abort();
    this.#eventsAbort = undefined;
  }

  #markExpired() {
    this.#eventsExpired = true;
    this.#stopEvents();
    this.#clearRefreshTimers();
  }

  #clearRefreshTimers() {
    clearTimeout(this.#homeRefreshTimer);
    this.#homeRefreshTimer = undefined;
    this.#homeRefreshDeadline = 0;
    clearTimeout(this.#detailRefreshTimer);
    this.#detailRefreshTimer = undefined;
    this.#detailRefreshDeadline = 0;
  }

  async #streamLoop(ctrl: AbortController) {
    const openedAt = Date.now();
    let sawOpen = false;
    try {
      await this.api.events(
        (tick) => this.#onEvent(tick),
        ctrl.signal,
        () => {
          sawOpen = true;
          if (!ctrl.signal.aborted && !this.#stopped && !document.hidden) {
            this.#scheduleActiveRefresh();
          }
        },
      );
    } catch (err) {
      if (ctrl.signal.aborted || this.#stopped) return;
      if (err instanceof RequestError && err.expired) {
        this.#markExpired();
        if (this.detailID) this.detailIssue = "expired";
        else this.homeIssue = "expired";
        return;
      }
    } finally {
      if (this.#eventsAbort === ctrl) this.#eventsAbort = undefined;
    }
    if (
      ctrl.signal.aborted ||
      this.#stopped ||
      document.hidden ||
      this.#eventsExpired
    ) {
      return;
    }
    if (sawOpen && Date.now() - openedAt >= eventHealthyMs) {
      this.#eventsBackoff = eventBackoffMinMs;
    }
    const delay = Math.round(
      this.#eventsBackoff * (0.85 + Math.random() * 0.3),
    );
    this.#eventsBackoff = Math.min(this.#eventsBackoff * 2, eventBackoffMaxMs);
    this.#reconnectTimer = setTimeout(() => {
      this.#reconnectTimer = undefined;
      this.#startEvents();
    }, delay);
  }

  #onEvent(tick: EventTick) {
    if (this.#stopped || document.hidden || ignoredEventKinds.has(tick.kind)) {
      return;
    }
    if (this.detailID) {
      this.#homeStale = true;
      if (
        !this.writing &&
        (!tick.bead ||
          tick.bead === this.detailID ||
          this.detail?.children?.some((child) => child.id === tick.bead))
      ) {
        this.#scheduleDetailRefresh();
      }
      return;
    }
    this.#scheduleHomeRefresh();
  }

  #scheduleActiveRefresh() {
    if (this.detailID) {
      this.#homeStale = true;
      if (!this.writing) this.#scheduleDetailRefresh();
    } else {
      this.#scheduleHomeRefresh();
    }
  }

  #scheduleHomeRefresh() {
    this.#homeStale = true;
    const now = Date.now();
    if (!this.#homeRefreshDeadline) {
      this.#homeRefreshDeadline = now + eventMaxWaitMs;
    }
    const delay = Math.max(
      0,
      Math.min(eventDebounceMs, this.#homeRefreshDeadline - now),
    );
    clearTimeout(this.#homeRefreshTimer);
    this.#homeRefreshTimer = setTimeout(() => {
      this.#homeRefreshTimer = undefined;
      this.#homeRefreshDeadline = 0;
      if (!this.#stopped && !document.hidden && !this.detailID) {
        void this.loadHome();
      }
    }, delay);
  }

  #scheduleDetailRefresh() {
    const id = this.detailID;
    if (!id) return;
    const now = Date.now();
    if (!this.#detailRefreshDeadline) {
      this.#detailRefreshDeadline = now + eventMaxWaitMs;
    }
    const delay = Math.max(
      0,
      Math.min(eventDebounceMs, this.#detailRefreshDeadline - now),
    );
    clearTimeout(this.#detailRefreshTimer);
    this.#detailRefreshTimer = setTimeout(() => {
      this.#detailRefreshTimer = undefined;
      this.#detailRefreshDeadline = 0;
      if (!this.#stopped && !document.hidden && this.detailID === id) {
        void this.#loadDetail(id, true);
      }
    }, delay);
  }

  goBack = () => {
    if (this.mediaCompare) {
      this.mediaCompare = undefined;
    } else if (this.mediaNoteOpen) {
      this.mediaNoteOpen = false;
    } else if (this.mediaIndex !== undefined) {
      this.mediaIndex = undefined;
    } else if (this.detailID) {
      if (this.detailStack.length > 0) {
        const prev = this.detailStack[this.detailStack.length - 1];
        this.detailStack = this.detailStack.slice(0, -1);
        void this.#loadDetail(prev, false);
        return;
      }
      clearTimeout(this.#detailRefreshTimer);
      this.#detailRefreshTimer = undefined;
      this.#detailRefreshDeadline = 0;
      this.#detailRequest?.abort();
      this.detailID = "";
      this.detail = undefined;
      this.detailLoading = false;
      this.detailUpdatedAt = undefined;
      this.detailIssue = undefined;
      if (this.#homeStale) {
        this.#homeStale = false;
        void this.loadHome();
      }
    } else {
      this.tab = "parcels";
    }
  };

  selectTab = (next: Tab) => {
    if (this.tab === next) return;
    this.tab = next;
    haptic?.selectionChanged();
  };

  selectFilter = (next: Filter) => {
    if (this.filter === next) return;
    this.filter = next;
    haptic?.selectionChanged();
  };

  selectSort = (next: SortMode) => {
    if (this.sort === next) return;
    this.sort = next;
    haptic?.selectionChanged();
  };

  loadHome = async () => {
    clearTimeout(this.#homeRefreshTimer);
    this.#homeRefreshTimer = undefined;
    this.#homeRefreshDeadline = 0;
    this.#homeStale = false;
    this.#homeRequest?.abort();
    const request = new AbortController();
    this.#homeRequest = request;
    this.homeLoading = true;
    this.homeIssue = undefined;
    try {
      const result = await this.api.json<Home>("/home", {
        signal: request.signal,
      });
      if (request.signal.aborted) return;
      if (
        !result?.counts ||
        (result.parcels !== null && !Array.isArray(result.parcels)) ||
        (result.lines !== undefined &&
          result.lines !== null &&
          !Array.isArray(result.lines))
      ) {
        throw new Error("Invalid Mini App home response");
      }
      this.home = result;
      this.homeUpdatedAt = Date.now();
      this.homeIssue = undefined;
    } catch (err) {
      if (!request.signal.aborted) {
        this.homeIssue = issueOf(err);
        if (this.homeIssue === "expired") this.#markExpired();
      }
    } finally {
      if (!request.signal.aborted) this.homeLoading = false;
    }
  };

  // Loads a bead's detail. A refresh of the open bead keeps the shown detail
  // when the request fails; opening another bead starts from a blank one.
  async #loadDetail(id: string, refresh: boolean) {
    if (this.#homeRefreshTimer) {
      clearTimeout(this.#homeRefreshTimer);
      this.#homeRefreshTimer = undefined;
      this.#homeRefreshDeadline = 0;
      this.#homeStale = true;
    }
    clearTimeout(this.#detailRefreshTimer);
    this.#detailRefreshTimer = undefined;
    this.#detailRefreshDeadline = 0;
    this.#detailRequest?.abort();
    const request = new AbortController();
    this.#detailRequest = request;
    this.mediaIndex = refresh ? this.mediaIndex : undefined;
    this.mediaCompare = refresh ? this.mediaCompare : undefined;
    if (!refresh) this.mediaNoteOpen = false;
    this.detailID = id;
    this.detailLoading = true;
    if (!refresh) {
      this.detail = undefined;
      this.detailUpdatedAt = undefined;
    }
    this.detailIssue = undefined;
    try {
      const result = await this.api.json<Detail>(
        `/beads/${encodeURIComponent(id)}`,
        { signal: request.signal },
      );
      if (request.signal.aborted) return;
      if (result?.id !== id)
        throw new Error("Invalid Mini App detail response");
      this.detail = result;
      this.detailUpdatedAt = Date.now();
    } catch (err) {
      if (!request.signal.aborted) {
        this.detailIssue = issueOf(err);
        if (this.detailIssue === "expired") this.#markExpired();
      }
    } finally {
      if (!request.signal.aborted) this.detailLoading = false;
    }
  }

  openDetail = (id: string) => {
    haptic?.selectionChanged();
    if (this.detailID && this.detailID !== id) {
      this.detailStack = [...this.detailStack, this.detailID];
    }
    return this.#loadDetail(id, this.detailID === id);
  };

  retry = () => {
    haptic?.impactOccurred("light");
    if (!this.#eventsExpired && !this.#eventsAbort && !document.hidden) {
      this.#eventsBackoff = eventBackoffMinMs;
      this.#startEvents();
    }
    if (this.detailID) return this.#loadDetail(this.detailID, true);
    return this.loadHome();
  };

  showToast(
    message: string,
    action?: ToastAction,
    durationMs = action ? 5_000 : 2_600,
  ) {
    // A plain toast must not steal an action toast's timer: hold-then-note
    // would otherwise drop Undo. runToastAction clears first, so the undo
    // path's own confirmation still shows.
    if (!action && this.toastAction) return;
    this.toast = message;
    this.toastAction = action;
    clearTimeout(this.#toastTimer);
    this.#toastTimer = setTimeout(() => {
      this.toast = "";
      this.toastAction = undefined;
    }, durationMs);
  }

  runToastAction = () => {
    const action = this.toastAction;
    if (!action || this.writing) return;
    this.toast = "";
    this.toastAction = undefined;
    clearTimeout(this.#toastTimer);
    action.run();
  };

  async #post<T extends { ok: boolean } = { ok: boolean }>(
    path: string,
    body: unknown,
  ): Promise<T> {
    const result = await this.api.json<T>(path, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    });
    if (result?.ok !== true)
      throw new Error("Invalid Mini App action response");
    return result;
  }

  async #handleWriteError(id: string, err: unknown) {
    haptic?.notificationOccurred("error");
    if (err instanceof RequestError && err.expired) {
      // initData was refused: surface the expired banner on the live view.
      // The write is dead; never replay it or refresh around it.
      this.#markExpired();
      if (this.detailID) this.detailIssue = "expired";
      else this.homeIssue = "expired";
    } else if (err instanceof RequestError && err.status === 409) {
      this.showToast(this.tr("mini.stale_revision"));
      void this.loadHome();
      if (this.detailID === id) await this.#loadDetail(id, true);
    } else {
      this.showToast(this.tr("mini.action_failed"));
    }
  }

  openAsk = async (cardID: string) => {
    if (!this.detail || this.openingAsk) return;
    this.openingCardID = cardID;
    try {
      await this.#post(
        `/beads/${encodeURIComponent(this.detail.id)}/open-ask`,
        {
          card_id: cardID,
        },
      );
      haptic?.notificationOccurred("success");
      webApp?.close();
    } catch (err) {
      haptic?.notificationOccurred("error");
      if (err instanceof RequestError && err.expired) {
        this.#markExpired();
        this.detailIssue = "expired";
      } else {
        this.showToast(this.tr("mini.open_ask_failed"));
      }
    } finally {
      this.openingCardID = "";
    }
  };

  writeBead = async (move?: Move, note = "", expectedRevision?: string) => {
    const revision = expectedRevision || this.detail?.revision;
    if (!this.detail || !revision || this.writing) return;
    const { id } = this.detail;
    this.writing = true;
    try {
      await this.#post(
        `/beads/${encodeURIComponent(id)}/${move ? "move" : "release"}`,
        {
          revision,
          outcome: move?.kind === "done" ? move.outcome : undefined,
          to: move?.kind === "advance" ? move.to : undefined,
          note: move ? note : undefined,
        },
      );
      haptic?.notificationOccurred("success");
      void this.loadHome();
      if (this.detailID === id) await this.#loadDetail(id, true);
    } catch (err) {
      await this.#handleWriteError(id, err);
    } finally {
      this.writing = false;
    }
  };

  addNote = async (text: string): Promise<boolean> => {
    const trimmed = text.trim();
    if (!this.detail || !trimmed || this.writing) return false;
    const { id } = this.detail;
    this.writing = true;
    try {
      await this.#post(`/beads/${encodeURIComponent(id)}/note`, {
        text: trimmed,
      });
      haptic?.notificationOccurred("success");
      this.showToast(this.tr("mini.note_added"));
      if (this.detailID === id) await this.#loadDetail(id, true);
      return true;
    } catch (err) {
      await this.#handleWriteError(id, err);
      return false;
    } finally {
      this.writing = false;
    }
  };

  toggleHold = async (
    hold: boolean,
    expectedRevision?: string,
    beadID?: string,
    allowUndo = true,
  ) => {
    const id = beadID || this.detail?.id;
    const revision = expectedRevision || this.detail?.revision;
    if (!id || !revision || this.writing) return;
    this.writing = true;
    try {
      const res = await this.#post<{
        ok: boolean;
        hold?: boolean;
        revision?: string;
      }>(`/beads/${encodeURIComponent(id)}/hold`, { hold, revision });
      haptic?.notificationOccurred("success");
      const nextHold = res.hold ?? hold;
      const nextRev = res.revision;
      void this.loadHome();
      if (this.detailID === id) await this.#loadDetail(id, true);
      const undoRev =
        nextRev || (this.detailID === id ? this.detail?.revision : undefined);
      const message = this.tr(nextHold ? "mini.bead_held" : "mini.bead_unheld");
      if (allowUndo && undoRev) {
        this.showToast(
          message,
          {
            label: this.tr("mini.undo"),
            run: () => void this.toggleHold(!nextHold, undoRev, id, false),
          },
          5_000,
        );
      } else {
        this.showToast(message);
      }
    } catch (err) {
      await this.#handleWriteError(id, err);
    } finally {
      this.writing = false;
    }
  };

  cancelBead = async (reason: string, expectedRevision?: string) => {
    const trimmed = reason.trim();
    const revision = expectedRevision || this.detail?.revision;
    if (!this.detail || !revision || !trimmed || this.writing) return;
    const { id } = this.detail;
    this.writing = true;
    try {
      await this.#post(`/beads/${encodeURIComponent(id)}/cancel`, {
        revision,
        reason: trimmed,
      });
      haptic?.notificationOccurred("success");
      this.showToast(this.tr("mini.bead_cancelled"));
      void this.loadHome();
      if (this.detailID === id) await this.#loadDetail(id, true);
    } catch (err) {
      await this.#handleWriteError(id, err);
    } finally {
      this.writing = false;
    }
  };

  askYardmaster = async () => {
    const id = this.detailID;
    if (!id) return;
    haptic?.impactOccurred("light");
    const prefill = `${id} `;
    const username = this.bootstrap?.bot_username;
    if (username && webApp?.openTelegramLink) {
      webApp.openTelegramLink(
        `https://t.me/${encodeURIComponent(username)}?text=${encodeURIComponent(prefill)}`,
      );
    } else if (navigator.clipboard?.writeText) {
      try {
        await navigator.clipboard.writeText(prefill);
        this.showToast(this.tr("mini.copied", { id }));
      } catch {
        this.showToast(id);
      }
    } else {
      this.showToast(id);
    }
  };
}
