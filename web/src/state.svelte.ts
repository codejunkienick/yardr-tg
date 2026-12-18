import {
  type Bootstrap,
  type Detail,
  type EventTick,
  type Filter,
  filterInboxItems,
  formatDuration,
  type Home,
  type InboxFilter,
  type InboxItem,
  type InboxResponse,
  type InboxScope,
  inboxFilterCounts,
  type Move,
  miniAPI,
  RequestError,
  type SortMode,
  type Translate,
} from "./api";
import {
  CrewActivity,
  LineReader,
  TimersActivity,
} from "./linesActivity.svelte";
import { isImageItem, remapSelection } from "./media";
import { haptic, parseStartBead, webApp } from "./telegram";

export type Tab = "parcels" | "lines";
export type LinesSection = "depots" | "crew" | "timers";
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

// Timer changes that reread the Timers list; nothing else does.
const timerKinds = new Set([
  "timer",
  "timer_set",
  "timer_removed",
  "timer_dropped",
]);

// Chat/crew/mail chatter that never alters Mini App parcel or line projections.
const ignoredEventKinds = new Set([
  "hook",
  "hook_rejected",
  "hook_blocked",
  "inbox_read",
  "inbox_shown",
  "replied",
  "mail",
  "mail_read",
  "notifications_read",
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
  "timer_set",
  "timer_removed",
  "timer_dropped",
]);

const inboxIgnoredEventKinds = new Set([
  "inbox_shown",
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
  "timer_set",
  "timer_removed",
  "timer_dropped",
]);

function invalidatesInbox(kind: string): boolean {
  if (!kind || inboxIgnoredEventKinds.has(kind)) return false;
  return (
    kind === "mail" ||
    kind === "mail_read" ||
    kind === "inbox_read" ||
    kind === "replied" ||
    kind === "hook" ||
    kind === "notifications_read" ||
    kind === "notification" ||
    kind === "noted" ||
    kind === "note" ||
    kind === "ask" ||
    kind === "asked" ||
    kind === "answered" ||
    kind === "peer_message_sent" ||
    kind === "peer_message_failed" ||
    kind.startsWith("mail_") ||
    kind.startsWith("notification") ||
    kind.startsWith("ask") ||
    kind.startsWith("card") ||
    kind.startsWith("note") ||
    kind.startsWith("subscrib") ||
    kind.startsWith("subscription") ||
    kind.startsWith("hook") ||
    kind.startsWith("bead_") ||
    !ignoredEventKinds.has(kind)
  );
}

const inboxScopeKey = "mini.inbox_scope";

function readInboxScope(): InboxScope {
  try {
    return sessionStorage.getItem(inboxScopeKey) === "crew" ? "crew" : "mine";
  } catch {
    return "mine";
  }
}

export class MiniState {
  readonly initData = webApp?.initData ?? "";
  readonly api = miniAPI(this.initData);

  bootstrap = $state<Bootstrap>();
  launchError = $state(false);
  tab = $state<Tab>("parcels");
  filter = $state<Filter>("in_transit");
  sort = $state<SortMode>("attention");
  sortOpen = $state(false);
  parcelSelectedID = $state("");
  parcelFocusID = $state("");
  parcelScrollTop = 0;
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
  inboxOpen = $state(false);
  inbox = $state<InboxResponse>();
  inboxLoading = $state(false);
  inboxUpdatedAt = $state<number>();
  inboxIssue = $state<Issue>();
  inboxStale = $state(false);
  inboxStaleCards = $state<Record<string, number>>({});
  inboxFilter = $state<InboxFilter>("all");
  inboxScope = $state<InboxScope>(readInboxScope());
  inboxSelectedKey = $state("");
  inboxSourcesOpen = $state(false);
  inboxWide = $state(false);
  inboxScrollTop = 0;
  inboxFocusKey = "";
  returnFocusInboxBtn = false;
  returnFocusSourcesBtn = false;
  mediaIndex = $state<number>();
  mediaCompare = $state<[number, number]>();
  mediaNoteOpen = $state(false);
  linesBacklog = $state<Record<string, boolean>>({});
  linesLandings = $state<Record<string, boolean>>({});
  linesQuota = $state<boolean | null>(null);
  linesSection = $state<LinesSection>("depots");
  linesDepotsScroll = 0;
  /** Crew member whose timers count regains focus after Back. */
  crewFocus = $state("");
  openingCardID = $state("");
  writing = $state(false);
  now = $state(Date.now());
  toast = $state("");
  toastAction = $state<ToastAction>();

  #toastTimer: ReturnType<typeof setTimeout> | undefined;
  #homeRequest: AbortController | undefined;
  #detailRequest: AbortController | undefined;
  #inboxRequest: AbortController | undefined;
  #eventsAbort: AbortController | undefined;
  #reconnectTimer: ReturnType<typeof setTimeout> | undefined;
  #homeRefreshTimer: ReturnType<typeof setTimeout> | undefined;
  #detailRefreshTimer: ReturnType<typeof setTimeout> | undefined;
  #inboxRefreshTimer: ReturnType<typeof setTimeout> | undefined;
  #homeRefreshDeadline = 0;
  #detailRefreshDeadline = 0;
  #inboxRefreshDeadline = 0;
  #inboxRefreshPending = false;
  #inboxStaleSeq = 0;
  #eventsBackoff = eventBackoffMinMs;
  #eventsExpired = false;
  #homeStale = false;
  #stopped = false;

  // One read-only crew line terminal, open only while Crew is on screen.
  readonly lineReader = new LineReader({
    load: (key, signal) => this.api.crewScreen(key, signal),
    onExpired: () => {
      this.#markExpired();
      this.homeIssue = "expired";
    },
    onEnded: () => this.crew.signal(),
  });

  readonly crew = new CrewActivity({
    load: (signal) => this.api.crew(signal),
    onExpired: () => {
      this.#markExpired();
      this.homeIssue = "expired";
    },
    onData: (roster) => this.lineReader.sync(roster),
  });

  readonly timers = new TimersActivity({
    load: (signal) => this.api.timers(signal),
    onExpired: () => {
      this.#markExpired();
      this.homeIssue = "expired";
    },
  });

  readonly tr: Translate = (key, vars) => {
    let text = this.bootstrap?.strings?.[key] || key;
    for (const [name, value] of Object.entries(vars ?? {})) {
      text = text.replaceAll(`{${name}}`, () => String(value));
    }
    return text;
  };

  crewVisible = $derived(
    this.tab === "lines" &&
      this.linesSection === "crew" &&
      !this.detailID &&
      !this.inboxOpen,
  );
  timersVisible = $derived(
    this.tab === "lines" &&
      this.linesSection === "timers" &&
      !this.detailID &&
      !this.inboxOpen,
  );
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
  destination = $derived(this.inboxOpen ? "inbox" : this.tab);
  backLabel = $derived(
    this.detailStack.at(-1) ||
      this.tr(this.tab === "lines" ? "mini.back_lines" : "mini.back_parcels"),
  );
  inboxItems = $derived(this.inbox?.items ?? []);
  inboxCounts = $derived(inboxFilterCounts(this.inboxItems));
  inboxFiltered = $derived(filterInboxItems(this.inboxItems, this.inboxFilter));
  inboxSelectedItem = $derived<InboxItem | undefined>(
    this.inboxFiltered.find((item) => item.key === this.inboxSelectedKey),
  );
  inboxSelectedAskStale = $derived(
    this.inboxStale ||
      this.inboxIssue === "offline" ||
      Boolean(
        this.inboxSelectedItem?.card_id &&
          this.inboxStaleCards[this.inboxSelectedItem.card_id],
      ),
  );
  issue = $derived(
    this.detailID
      ? this.detailIssue
      : this.inboxOpen
        ? this.inboxIssue
        : this.crewVisible
          ? this.crew.issue
          : this.timersVisible
            ? this.timers.issue
            : this.homeIssue,
  );
  hasContent = $derived(
    Boolean(
      this.detailID
        ? this.detail
        : this.inboxOpen
          ? this.inbox
          : this.crewVisible
            ? this.crew.roster
            : this.timersVisible
              ? this.timers.list
              : this.home,
    ),
  );
  loading = $derived(
    this.detailID
      ? this.detailLoading
      : this.inboxOpen
        ? this.inboxLoading
        : this.crewVisible
          ? this.crew.loading
          : this.timersVisible
            ? this.timers.loading
            : this.homeLoading,
  );
  updatedLabel = $derived(
    this.#ageLabel(
      this.detailID
        ? this.detailUpdatedAt
        : this.inboxOpen
          ? this.inboxUpdatedAt
          : this.crewVisible
            ? this.crew.updatedAt
            : this.timersVisible
              ? this.timers.updatedAt
              : this.homeUpdatedAt,
      "mini.updated",
    ),
  );
  // The queue beside an open reader is the retained home snapshot: the reader
  // owns event refresh, so the queue carries its own age instead.
  queueLabel = $derived(
    this.detailID
      ? this.#ageLabel(this.homeUpdatedAt, "mini.queue_snapshot")
      : "",
  );

  #ageLabel(at: number | undefined, prefix: string): string {
    if (!at) return "";
    const seconds = Math.max(0, Math.floor((this.now - at) / 1000));
    if (seconds < 5) return this.tr(`${prefix}_now`);
    return this.tr(`${prefix}_ago`, { age: formatDuration(seconds, this.tr) });
  }

  // Starts the clock, visibility watcher and bootstrap; returns the teardown.
  run(): () => void {
    this.#stopped = false;
    const launch = new AbortController();
    const clock = setInterval(() => {
      if (document.hidden) return;
      this.now = Date.now();
      this.timers.due(this.now);
    }, 1000);
    const onVisibility = () => this.#onVisibilityChange();
    document.addEventListener("visibilitychange", onVisibility);
    if (this.initData) void this.#start(launch.signal);
    return () => {
      this.#stopped = true;
      this.crew.hide();
      this.timers.hide();
      this.lineReader.close();
      document.removeEventListener("visibilitychange", onVisibility);
      launch.abort();
      this.#stopEvents();
      this.#clearRefreshTimers();
      this.#homeRequest?.abort();
      this.#detailRequest?.abort();
      this.#inboxRequest?.abort();
      this.#inboxRequest = undefined;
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
        // A deep link is a root selection; its row may be absent from home.
        this.parcelSelectedID = startBead;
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
      this.crew.hide();
      this.timers.hide();
      this.lineReader.pause();
      return;
    }
    this.now = Date.now();
    if (!this.bootstrap || this.#eventsExpired) return;
    this.#eventsBackoff = eventBackoffMinMs;
    if (this.detailID) {
      this.#homeStale = true;
      void this.#loadDetail(this.detailID, true);
    } else if (this.inboxOpen) {
      this.#homeStale = true;
      void this.loadInbox();
    } else {
      void this.loadHome();
    }
    this.#syncCrew();
    this.#startEvents();
  }

  // Each Lines read runs only while its section is on screen; Crew also
  // needs the timers for its counts and preview. Anything else hides them.
  // A hidden page pauses an open line terminal; leaving Crew closes it.
  #syncCrew() {
    const shown = this.crewVisible && !this.#stopped && !this.#eventsExpired;
    const live = !this.#stopped && !this.#eventsExpired && !document.hidden;
    if (!shown) this.lineReader.close();
    if (shown && live) {
      this.crew.show();
      this.lineReader.resume();
    } else {
      this.crew.hide();
      this.lineReader.pause();
    }
    if ((this.crewVisible || this.timersVisible) && live) this.timers.show();
    else this.timers.hide();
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
    this.#clearToast();
    this.#homeRequest?.abort();
    this.#detailRequest?.abort();
    this.homeLoading = false;
    this.detailLoading = false;
    this.homeIssue = "expired";
    if (this.detailID) this.detailIssue = "expired";
    this.crew.expire();
    this.timers.expire();
    this.lineReader.expire();
    this.#stopEvents();
    this.#clearRefreshTimers();
    this.#inboxRequest?.abort();
    this.#inboxRequest = undefined;
    this.inbox = undefined;
    this.inboxSelectedKey = "";
    this.inboxSourcesOpen = false;
    this.inboxUpdatedAt = undefined;
    this.inboxLoading = false;
    this.inboxStale = false;
    this.inboxStaleCards = {};
    if (this.inboxOpen) this.inboxIssue = "expired";
  }

  #clearRefreshTimers() {
    clearTimeout(this.#homeRefreshTimer);
    this.#homeRefreshTimer = undefined;
    this.#homeRefreshDeadline = 0;
    clearTimeout(this.#detailRefreshTimer);
    this.#detailRefreshTimer = undefined;
    this.#detailRefreshDeadline = 0;
    clearTimeout(this.#inboxRefreshTimer);
    this.#inboxRefreshTimer = undefined;
    this.#inboxRefreshDeadline = 0;
    this.#inboxRefreshPending = false;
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
        else if (this.inboxOpen) this.inboxIssue = "expired";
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
    if (this.#stopped || document.hidden) {
      return;
    }
    if (this.inboxOpen && !this.detailID) {
      if (!ignoredEventKinds.has(tick.kind)) {
        this.#homeStale = true;
      }
      if (invalidatesInbox(tick.kind)) {
        this.#scheduleInboxRefresh();
      }
      return;
    }
    if (
      this.crewVisible &&
      (tick.kind.startsWith("crew_") ||
        tick.kind === "session_stalled" ||
        tick.kind === "nudge_held")
    ) {
      this.crew.signal();
      return;
    }
    if ((this.crewVisible || this.timersVisible) && timerKinds.has(tick.kind)) {
      this.timers.signal();
      return;
    }
    if (ignoredEventKinds.has(tick.kind)) {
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
    } else if (this.inboxOpen) {
      this.#homeStale = true;
      this.#scheduleInboxRefresh();
    } else {
      this.#scheduleHomeRefresh();
      if (this.crewVisible) this.crew.signal();
      this.timers.signal();
    }
  }

  #scheduleInboxRefresh() {
    if (this.#eventsExpired || !this.inboxOpen || this.detailID) return;
    if (this.#inboxRequest) {
      this.#inboxRefreshPending = true;
      return;
    }
    const now = Date.now();
    if (!this.#inboxRefreshDeadline) {
      this.#inboxRefreshDeadline = now + eventMaxWaitMs;
    }
    const delay = Math.max(
      0,
      Math.min(eventDebounceMs, this.#inboxRefreshDeadline - now),
    );
    clearTimeout(this.#inboxRefreshTimer);
    this.#inboxRefreshTimer = setTimeout(() => {
      this.#inboxRefreshTimer = undefined;
      this.#inboxRefreshDeadline = 0;
      if (
        !this.#stopped &&
        !document.hidden &&
        this.inboxOpen &&
        !this.detailID &&
        !this.#eventsExpired
      ) {
        if (this.#inboxRequest) {
          this.#inboxRefreshPending = true;
          return;
        }
        void this.loadInbox();
      }
    }, delay);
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
      if (
        !this.#stopped &&
        !document.hidden &&
        !this.detailID &&
        !this.inboxOpen
      ) {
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
    if (this.sortOpen) {
      this.sortOpen = false;
    } else if (this.mediaCompare) {
      this.mediaCompare = undefined;
    } else if (this.mediaNoteOpen) {
      this.mediaNoteOpen = false;
    } else if (this.mediaIndex !== undefined) {
      this.mediaIndex = undefined;
    } else if (this.detailID) {
      if (this.detailStack.length > 0 && !this.#eventsExpired) {
        const prev = this.detailStack[this.detailStack.length - 1];
        this.detailStack = this.detailStack.slice(0, -1);
        void this.#loadDetail(prev, false);
        return;
      }
      this.#closeDetail();
      this.#syncCrew();
      this.#refreshStaleHome();
    } else if (this.inboxOpen) {
      if (this.inboxSourcesOpen) {
        this.closeInboxSources();
        return;
      }
      if (this.inboxSelectedKey && !this.inboxWide) {
        this.inboxFocusKey = this.inboxSelectedKey;
        this.inboxSelectedKey = "";
        return;
      }
      this.#exitInbox("parcels", true);
    } else if (this.tab === "lines" && this.linesSection === "timers") {
      // Opened from Crew, Back returns there, to the member's count.
      const from = this.timers.from;
      this.selectLinesSection(from === undefined ? "depots" : "crew");
      this.crewFocus = from ?? "";
    } else if (this.tab === "lines" && this.linesSection === "crew") {
      if (this.lineReader.name) this.closeLineReader();
      else this.selectLinesSection("depots");
    } else {
      this.tab = "parcels";
      this.#syncCrew();
    }
  };

  // Ends the open parcel context: no request, timer, media or child history
  // of it survives, so the next view never shows its fields.
  #closeDetail() {
    this.#clearToast();
    clearTimeout(this.#detailRefreshTimer);
    this.#detailRefreshTimer = undefined;
    this.#detailRefreshDeadline = 0;
    this.#detailRequest?.abort();
    this.detailID = "";
    this.detail = undefined;
    this.detailStack = [];
    this.detailLoading = false;
    this.detailUpdatedAt = undefined;
    this.detailIssue = undefined;
    this.mediaIndex = undefined;
    this.mediaCompare = undefined;
    this.mediaNoteOpen = false;
    if (this.tab === "parcels" && !this.parcelFocusID) {
      this.parcelFocusID = this.parcelSelectedID;
    }
  }

  #refreshStaleHome() {
    if (!this.#homeStale || this.#eventsExpired) return;
    this.#homeStale = false;
    void this.loadHome();
  }

  #exitInbox(next: Tab, restoreFocus: boolean) {
    this.#cancelInboxRead();
    this.inboxOpen = false;
    this.inboxSelectedKey = "";
    this.inboxSourcesOpen = false;
    this.inboxLoading = false;
    this.inboxFocusKey = "";
    this.returnFocusSourcesBtn = false;
    this.returnFocusInboxBtn = restoreFocus;
    this.tab = next;
    this.#syncCrew();
    this.#refreshStaleHome();
  }

  selectTab = (next: Tab) => {
    this.sortOpen = false;
    if (this.inboxOpen) {
      this.#exitInbox(next, false);
      haptic?.selectionChanged();
      return;
    }
    if (this.tab === next && !this.detailID) return;
    if (this.detailID) {
      this.#closeDetail();
      if (this.tab !== next) this.parcelFocusID = "";
      this.#refreshStaleHome();
    }
    this.tab = next;
    this.#syncCrew();
    haptic?.selectionChanged();
  };

  closeLineReader = () => {
    if (!this.lineReader.name) return;
    this.lineReader.close();
    haptic?.selectionChanged();
  };

  selectLinesSection = (next: LinesSection) => {
    if (this.linesSection === next) return;
    if (next !== "timers") this.timers.by = "";
    this.timers.from = undefined;
    this.linesSection = next;
    this.#syncCrew();
    haptic?.selectionChanged();
  };

  /** Crew's count (by) or preview (open) lands in the shared Timers list. */
  showTimers = (o: { by?: string; open?: string; member?: string }) => {
    this.selectLinesSection("timers");
    this.timers.by = o.by ?? "";
    this.timers.open = o.open ?? "";
    this.timers.from = o.member ?? "";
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
    if (this.#eventsExpired) return;
    if (this.inboxOpen) {
      this.#homeStale = true;
      return;
    }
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
    if (this.#eventsExpired) return;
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
    if (this.detailID && this.detailID !== id) this.#clearToast();
    this.detailID = id;
    this.#syncCrew();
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
      // Rebind open overlays before publishing the new list, including when
      // every attachment disappears and the gallery itself unmounts.
      if (refresh && (this.mediaIndex !== undefined || this.mediaCompare)) {
        const before = this.detail?.media ?? [];
        const after = result.media ?? [];
        if (this.mediaIndex !== undefined) {
          [this.mediaIndex] = remapSelection(
            [this.mediaIndex],
            before,
            after,
            () => true,
          );
          if (this.mediaIndex === undefined) this.mediaNoteOpen = false;
        }
        if (this.mediaCompare) {
          const pair = remapSelection(this.mediaCompare, before, after, (i) =>
            isImageItem(after[i]),
          );
          this.mediaCompare =
            pair.length === 2 ? [pair[0], pair[1]] : undefined;
        }
      }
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

  // Opens a parcel from a list root (queue, Lines, deep link): it replaces the
  // selection and drops child history. The parcel already shown (root or
  // child) refreshes in place and keeps its drafts; any other ID starts a new
  // context.
  selectParcel = (id: string) => {
    if (!id || this.#eventsExpired) return;
    haptic?.selectionChanged();
    if (this.tab === "parcels" && !this.inboxOpen) this.parcelSelectedID = id;
    this.parcelFocusID = id;
    this.detailStack = [];
    return this.#loadDetail(id, this.detailID === id);
  };

  // Child traversal from the open reader: pushes the shown parcel for Back.
  openDetail = (id: string) => {
    if (this.#eventsExpired) return;
    if (!this.detailID) return this.selectParcel(id);
    haptic?.selectionChanged();
    if (this.detailID !== id) {
      this.detailStack = [...this.detailStack, this.detailID];
    }
    return this.#loadDetail(id, this.detailID === id);
  };

  // Write callbacks for one shown parcel. Once another parcel (or none) is
  // shown they refuse without a request, so an armed control never lands on
  // another ID; the server still checks the revision.
  actionsFor(id: string) {
    const live = () =>
      !this.#eventsExpired && this.detailID === id && this.detail?.id === id;
    return {
      writeBead: (move?: Move, note?: string, revision?: string) =>
        live() ? this.writeBead(move, note, revision) : undefined,
      addNote: async (text: string) => (live() ? this.addNote(text) : false),
      toggleHold: (hold: boolean, revision?: string) =>
        live() ? this.toggleHold(hold, revision, id) : undefined,
      cancelBead: (reason: string, revision?: string) =>
        live() ? this.cancelBead(reason, revision) : undefined,
      interruptSession: async (bead: string) => {
        if (!live() || bead !== id || !this.detail?.working)
          throw new RequestError(404);
        try {
          await this.api.interrupt(id);
        } catch (err) {
          if (err instanceof RequestError && err.expired) this.#markExpired();
          throw err;
        }
      },
      openAsk: (cardID: string) =>
        live() ? this.openAskFor(id, cardID) : undefined,
    };
  }

  openInbox = () => {
    if (this.inboxOpen) return;
    this.sortOpen = false;
    this.returnFocusInboxBtn = false;
    haptic?.selectionChanged();
    if (this.homeLoading) {
      this.#homeRequest?.abort();
      this.homeLoading = false;
      this.#homeStale = true;
    }
    if (this.detailID) {
      this.#closeDetail();
      this.parcelFocusID = "";
      this.#homeStale = true;
    }
    if (this.#homeRefreshTimer) {
      clearTimeout(this.#homeRefreshTimer);
      this.#homeRefreshTimer = undefined;
      this.#homeRefreshDeadline = 0;
      this.#homeStale = true;
    }
    this.inboxOpen = true;
    this.#syncCrew();
    this.inboxSelectedKey = "";
    this.inboxScrollTop = 0;
    this.inboxFocusKey = "";
    if (this.#eventsExpired) {
      this.inbox = undefined;
      this.inboxIssue = "expired";
      return;
    }
    return this.loadInbox();
  };

  selectInboxFilter = (next: InboxFilter) => {
    if (this.inboxFilter === next) return;
    this.inboxFilter = next;
    if (
      this.inboxSelectedKey &&
      !filterInboxItems(this.inboxItems, next).some(
        (item) => item.key === this.inboxSelectedKey,
      )
    ) {
      this.inboxSelectedKey = "";
    }
    this.inboxScrollTop = 0;
    haptic?.selectionChanged();
  };

  selectInboxScope = (next: InboxScope) => {
    if (this.inboxScope === next) return;
    this.inboxScope = next;
    try {
      sessionStorage.setItem(inboxScopeKey, next);
    } catch {}
    this.inbox = undefined;
    this.inboxSelectedKey = "";
    this.inboxFocusKey = "";
    this.inboxUpdatedAt = undefined;
    this.inboxScrollTop = 0;
    haptic?.selectionChanged();
    void this.loadInbox();
  };

  selectInboxItem = (key: string) => {
    if (!key) return;
    this.inboxSelectedKey = key;
    this.inboxFocusKey = key;
    haptic?.selectionChanged();
  };

  closeInboxItem = () => {
    if (!this.inboxSelectedKey) return;
    this.inboxFocusKey = this.inboxSelectedKey;
    this.inboxSelectedKey = "";
  };

  openInboxSources = () => {
    if (!this.inboxOpen || this.inboxIssue === "expired") return;
    this.inboxSourcesOpen = true;
    haptic?.selectionChanged();
  };

  closeInboxSources = () => {
    if (!this.inboxSourcesOpen) return;
    this.inboxSourcesOpen = false;
    this.returnFocusSourcesBtn = true;
  };

  #cancelInboxRead() {
    clearTimeout(this.#inboxRefreshTimer);
    this.#inboxRefreshTimer = undefined;
    this.#inboxRefreshDeadline = 0;
    this.#inboxRefreshPending = false;
    this.#inboxRequest?.abort();
    this.#inboxRequest = undefined;
  }

  loadInbox = async () => {
    if (this.#eventsExpired) {
      this.inbox = undefined;
      this.inboxSelectedKey = "";
      this.inboxIssue = "expired";
      this.inboxStale = false;
      this.inboxStaleCards = {};
      return;
    }
    this.#cancelInboxRead();
    const request = new AbortController();
    this.#inboxRequest = request;
    const startedSeq = this.#inboxStaleSeq;
    const scope = this.inboxScope;
    this.inboxLoading = true;
    this.inboxIssue = undefined;
    try {
      const result = await this.api.inbox(request.signal, scope);
      if (
        request.signal.aborted ||
        !this.inboxOpen ||
        scope !== this.inboxScope
      )
        return;
      if (
        !result ||
        !Array.isArray(result.items) ||
        !Array.isArray(result.unavailable) ||
        !Array.isArray(result.limited) ||
        (result.sources !== undefined && !Array.isArray(result.sources))
      ) {
        throw new Error("Invalid Mini App inbox response");
      }
      this.inbox = result;
      this.inboxUpdatedAt = Date.now();
      this.inboxIssue = undefined;
      this.inboxStale = false;
      const nextStaleCards: Record<string, number> = {};
      for (const [cardID, seq] of Object.entries(this.inboxStaleCards)) {
        if (seq > startedSeq) nextStaleCards[cardID] = seq;
      }
      this.inboxStaleCards = nextStaleCards;
      if (
        this.inboxSelectedKey &&
        !result.items.some((item) => item.key === this.inboxSelectedKey)
      ) {
        this.inboxSelectedKey = "";
      }
    } catch (err) {
      if (!request.signal.aborted) {
        const issue = issueOf(err);
        if (issue === "expired") {
          this.#markExpired();
          this.inboxIssue = "expired";
        } else {
          this.inboxIssue = issue;
          this.inboxStale = true;
        }
      }
    } finally {
      if (this.#inboxRequest === request) {
        this.#inboxRequest = undefined;
      }
      if (!request.signal.aborted) {
        this.inboxLoading = false;
        if (
          this.#inboxRefreshPending &&
          !this.#stopped &&
          !document.hidden &&
          this.inboxOpen &&
          !this.detailID &&
          !this.#eventsExpired
        ) {
          this.#inboxRefreshPending = false;
          this.#scheduleInboxRefresh();
        }
      }
    }
  };

  retry = () => {
    if (this.#eventsExpired) return;
    haptic?.impactOccurred("light");
    if (!this.#eventsAbort && !document.hidden) {
      this.#eventsBackoff = eventBackoffMinMs;
      this.#startEvents();
    }
    if (this.detailID) return this.#loadDetail(this.detailID, true);
    if (this.inboxOpen) return this.loadInbox();
    if (this.crewVisible) {
      void this.timers.refresh();
      return this.crew.refresh();
    }
    if (this.timersVisible) return this.timers.refresh();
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
    this.#toastTimer = setTimeout(() => this.#clearToast(), durationMs);
  }

  #clearToast() {
    this.toast = "";
    this.toastAction = undefined;
    clearTimeout(this.#toastTimer);
  }

  runToastAction = () => {
    const action = this.toastAction;
    if (!action || this.writing) return;
    this.#clearToast();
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

  openAskFor = async (beadID: string, cardID: string) => {
    const bead = beadID.trim();
    const card = cardID.trim();
    if (!bead || !card || this.openingAsk || this.#eventsExpired) return;
    if (
      this.inboxOpen &&
      !this.detailID &&
      (this.inboxStale ||
        this.inboxIssue === "offline" ||
        Boolean(this.inboxStaleCards[card]))
    ) {
      return;
    }
    this.openingCardID = card;
    try {
      await this.#post(`/beads/${encodeURIComponent(bead)}/open-ask`, {
        card_id: card,
      });
      haptic?.notificationOccurred("success");
      webApp?.close();
    } catch (err) {
      haptic?.notificationOccurred("error");
      if (err instanceof RequestError && err.expired) {
        this.#markExpired();
        if (this.detailID) this.detailIssue = "expired";
        else if (this.inboxOpen) this.inboxIssue = "expired";
        else this.homeIssue = "expired";
      } else if (this.inboxOpen && !this.detailID) {
        if (
          err instanceof RequestError &&
          (err.status === 404 || err.status === 409)
        ) {
          this.inboxStaleCards = {
            ...this.inboxStaleCards,
            [card]: ++this.#inboxStaleSeq,
          };
        }
        const msgKey =
          err instanceof RequestError && err.status === 404
            ? "mini.inbox_ask_gone"
            : err instanceof RequestError && err.status === 409
              ? "mini.inbox_ask_unconfirmed"
              : "mini.open_ask_failed";
        this.showToast(this.tr(msgKey), {
          label: this.tr("mini.refresh"),
          run: () => void this.retry(),
        });
      } else {
        this.showToast(this.tr("mini.open_ask_failed"));
      }
    } finally {
      this.openingCardID = "";
    }
  };

  openAsk = async (cardID: string) => {
    if (!this.detail) return;
    return this.openAskFor(this.detail.id, cardID);
  };

  writeBead = async (move?: Move, note = "", expectedRevision?: string) => {
    const revision = expectedRevision || this.detail?.revision;
    if (this.#eventsExpired || !this.detail || !revision || this.writing)
      return;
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
    if (this.#eventsExpired || !this.detail || !trimmed || this.writing)
      return false;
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
    if (
      this.#eventsExpired ||
      !id ||
      this.detailID !== id ||
      !revision ||
      this.writing
    )
      return;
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
      if (this.detailID !== id || this.#eventsExpired) return;
      const undoRev = nextRev || this.detail?.revision;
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
    if (
      this.#eventsExpired ||
      !this.detail ||
      !revision ||
      !trimmed ||
      this.writing
    )
      return;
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
