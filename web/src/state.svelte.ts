import {
  type Bootstrap,
  type Detail,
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

const issueOf = (err: unknown): Issue =>
  err instanceof RequestError && err.expired ? "expired" : "offline";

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
  detailLoading = $state(false);
  detailUpdatedAt = $state<number>();
  detailIssue = $state<Issue>();
  mediaIndex = $state<number>();
  openingCardID = $state("");
  writing = $state(false);
  now = $state(Date.now());
  toast = $state("");

  #toastTimer: ReturnType<typeof setTimeout> | undefined;
  #homeRequest: AbortController | undefined;
  #detailRequest: AbortController | undefined;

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
    return this.tr("mini.updated_ago", { age: formatDuration(seconds) });
  });

  // Starts the clock and the bootstrap; returns the teardown.
  run(): () => void {
    const launch = new AbortController();
    const clock = setInterval(() => {
      this.now = Date.now();
    }, 1000);
    if (this.initData) void this.#start(launch.signal);
    return () => {
      launch.abort();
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
    } catch {
      if (!signal.aborted) this.launchError = true;
    }
  }

  goBack = () => {
    if (this.mediaIndex !== undefined) {
      this.mediaIndex = undefined;
    } else if (this.detailID) {
      this.#detailRequest?.abort();
      this.detailID = "";
      this.detail = undefined;
      this.detailLoading = false;
      this.detailUpdatedAt = undefined;
      this.detailIssue = undefined;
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
      if (!request.signal.aborted) this.homeIssue = issueOf(err);
    } finally {
      if (!request.signal.aborted) this.homeLoading = false;
    }
  };

  // Loads a bead's detail. A refresh of the open bead keeps the shown detail
  // when the request fails; opening another bead starts from a blank one.
  async #loadDetail(id: string, refresh: boolean) {
    this.#detailRequest?.abort();
    const request = new AbortController();
    this.#detailRequest = request;
    this.mediaIndex = refresh ? this.mediaIndex : undefined;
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
      if (!request.signal.aborted) this.detailIssue = issueOf(err);
    } finally {
      if (!request.signal.aborted) this.detailLoading = false;
    }
  }

  openDetail = (id: string) => {
    haptic?.selectionChanged();
    return this.#loadDetail(id, false);
  };

  retry = () => {
    haptic?.impactOccurred("light");
    if (this.detailID) return this.#loadDetail(this.detailID, true);
    return this.loadHome();
  };

  showToast(message: string) {
    this.toast = message;
    clearTimeout(this.#toastTimer);
    this.#toastTimer = setTimeout(() => {
      this.toast = "";
    }, 2600);
  }

  async #post(path: string, body: unknown) {
    const result = await this.api.json<{ ok: boolean }>(path, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    });
    if (result?.ok !== true)
      throw new Error("Invalid Mini App action response");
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
    } catch {
      haptic?.notificationOccurred("error");
      this.showToast(this.tr("mini.open_ask_failed"));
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
      haptic?.notificationOccurred("error");
      if (err instanceof RequestError && err.status === 409) {
        this.showToast(this.tr("mini.stale_revision"));
        void this.loadHome();
        if (this.detailID === id) await this.#loadDetail(id, true);
      } else {
        this.showToast(this.tr("mini.action_failed"));
      }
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
