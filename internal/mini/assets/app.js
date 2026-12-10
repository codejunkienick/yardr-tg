(() => {
  const webApp = window.Telegram?.WebApp;
  const backButton = webApp?.BackButton;
  const haptic = webApp?.HapticFeedback;

  const el = (id) => document.getElementById(id);
  const mk = (tag, cls, text) => {
    const node = document.createElement(tag);
    if (cls) node.className = cls;
    if (text !== undefined && text !== null) node.textContent = text;
    return node;
  };

  const state = {
    initData: "",
    botUsername: "",
    yard: "",
    strings: {},
    tab: "parcels",
    filter: "in_transit",
    home: null,
    detail: null,
    detailID: "",
    toastTimer: 0,
  };

  function tr(key, vars) {
    let text = state.strings[key] || key;
    if (vars) {
      for (const [k, v] of Object.entries(vars)) {
        text = text.replaceAll("{" + k + "}", String(v));
      }
    }
    return text;
  }

  function showToast(msg) {
    const box = el("toast");
    box.textContent = msg;
    box.hidden = false;
    clearTimeout(state.toastTimer);
    state.toastTimer = setTimeout(() => { box.hidden = true; }, 2600);
  }

  function fmtDur(sec) {
    if (!sec || sec < 0) return "";
    if (sec < 60) return Math.floor(sec) + "s";
    const m = Math.floor(sec / 60);
    if (m < 60) return m + "m";
    const h = Math.floor(m / 60);
    const rem = m % 60;
    return rem ? h + "h " + rem + "m" : h + "h";
  }

  function fmtAge(iso) {
    if (!iso) return "";
    const diff = Math.floor((Date.now() - Date.parse(iso)) / 1000);
    if (Number.isNaN(diff) || diff < 0) return "";
    return fmtDur(diff);
  }

  async function api(path, opts = {}) {
    const res = await fetch(path, {
      method: opts.method || "GET",
      headers: {
        "X-Telegram-Init-Data": state.initData,
        ...(opts.body ? { "Content-Type": "application/json" } : {}),
      },
      body: opts.body ? JSON.stringify(opts.body) : undefined,
      redirect: "error",
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.error || "request failed");
    return data;
  }

  function syncNav() {
    const inDetail = Boolean(state.detailID);
    el("topbar-home").hidden = inDetail;
    el("topbar-detail").hidden = !inDetail;
    el("chips").hidden = inDetail || state.tab !== "parcels";
    el("screen-parcels").hidden = inDetail || state.tab !== "parcels";
    el("screen-lines").hidden = inDetail || state.tab !== "lines";
    el("screen-detail").hidden = !inDetail;
    el("tabbar").hidden = inDetail;
    el("actionbar").hidden = !inDetail;

    const pTab = el("tab-parcels");
    const lTab = el("tab-lines");
    if (state.tab === "parcels") {
      pTab.setAttribute("aria-current", "page");
      lTab.removeAttribute("aria-current");
      el("view-title").textContent = tr("mini.parcels");
    } else {
      lTab.setAttribute("aria-current", "page");
      pTab.removeAttribute("aria-current");
      el("view-title").textContent = tr("mini.lines");
    }
    if (inDetail || state.tab !== "parcels") backButton?.show();
    else backButton?.hide();
  }

  function goBack() {
    if (state.detailID) {
      state.detailID = "";
      state.detail = null;
      syncNav();
      return;
    }
    if (state.tab !== "parcels") {
      state.tab = "parcels";
      syncNav();
    }
  }

  function renderChips() {
    const box = el("chips");
    box.replaceChildren();
    const counts = state.home?.counts || { in_transit: 0, moving: 0, your_turn: 0, blocking_asks: 0, held: 0 };
    const defs = [
      { id: "in_transit", label: tr("mini.chip.in_transit"), count: counts.in_transit, loud: "" },
      { id: "moving", label: tr("mini.chip.moving"), count: counts.moving, loud: "" },
      {
        id: "your_turn",
        label: tr("mini.chip.your_turn"),
        count: counts.blocking_asks > 0 ? counts.blocking_asks : counts.your_turn,
        loud: counts.blocking_asks > 0 ? "loud-wait" : "",
      },
      {
        id: "held",
        label: tr("mini.chip.held"),
        count: counts.held,
        loud: counts.held > 0 ? "loud-fault" : "",
      },
    ];
    for (const def of defs) {
      const btn = mk("button", "chip");
      btn.type = "button";
      btn.setAttribute("role", "tab");
      btn.setAttribute("aria-selected", String(state.filter === def.id));
      btn.append(document.createTextNode(def.label + " "));
      btn.append(mk("span", "chip-count" + (def.loud ? " " + def.loud : ""), String(def.count)));
      btn.addEventListener("click", () => {
        if (state.filter !== def.id) {
          state.filter = def.id;
          haptic?.selectionChanged();
          renderChips();
          renderParcels();
        }
      });
      box.append(btn);
    }
  }

  function renderStageDots(dots, dotState) {
    const bar = mk("span", "stage-bar");
    bar.setAttribute("aria-hidden", "true");
    const total = Math.max(1, dots?.total || 1);
    const cur = typeof dots?.current === "number" ? dots.current : 0;
    for (let i = 0; i < total; i++) {
      let cls = "sdot";
      if (i < cur) cls += " past";
      else if (i === cur) cls += " now-" + (dotState || "idle");
      bar.append(mk("i", cls));
    }
    return bar;
  }

  function parcelStatusParts(p) {
    const age = fmtAge(p.since);
    if (p.open_ask) {
      const bits = [p.stage, p.ask_number ? tr("mini.ask_label", { n: p.ask_number }) : "", age].filter(Boolean);
      return { left: bits.join(" · "), leftCls: "wait-txt", tag: tr("mini.status_your_turn"), tagCls: "eta-pill" };
    }
    if (p.held) {
      let text = p.remark || "";
      if (!text) text = tr("mini.status_held");
      else if (!text.toLowerCase().startsWith("held")) text = tr("mini.held_prefix", { reason: text });
      const bits = [text, age].filter(Boolean);
      return { left: bits.join(" · "), leftCls: "fault-txt", tag: tr("mini.status_held"), tagCls: "eta-pill" };
    }
    if (p.working) {
      const bits = [p.stage, p.model, age].filter(Boolean);
      const tag = p.expected ? tr("mini.eta", { value: p.expected }) : "";
      return { left: bits.join(" · "), leftCls: "", tag, tagCls: "eta-pill" };
    }
    if (p.parked_move) {
      const bits = [p.stage, tr("mini.ready_to_move"), age].filter(Boolean);
      return { left: bits.join(" · "), leftCls: "", tag: tr("mini.move_tag"), tagCls: "quiet-tag" };
    }
    const bits = [p.stage, p.remark || tr("mini.waiting"), age].filter(Boolean);
    const tag = p.expected ? tr("mini.eta", { value: p.expected }) : "";
    return { left: bits.join(" · "), leftCls: "", tag, tagCls: "eta-pill" };
  }

  function renderParcels() {
    const list = el("screen-parcels");
    list.replaceChildren();
    const home = state.home;
    if (!home) {
      list.append(mk("div", "empty-card", tr("mini.loading")));
      return;
    }
    const active = home.counts?.in_transit ?? 0;
    const yardBits = [home.yard || state.yard, tr("mini.active_count", { count: active })].filter(Boolean);
    el("yard-meta").textContent = yardBits.join(" · ");

    const items = (home.parcels || []).filter((p) => Boolean(p.filters?.[state.filter]));
    if (!items.length) {
      list.append(mk("div", "empty-card", tr("mini.empty")));
      return;
    }
    for (const p of items) {
      const card = mk("button", "parcel" + (p.state === "wait" ? " attention-wait" : p.state === "fault" ? " attention-fault" : ""));
      card.type = "button";
      const top = mk("div", "parcel-top");
      const idWrap = mk("span", "parcel-id");
      idWrap.append(mk("i", "dot " + (p.state || "idle")));
      idWrap.append(document.createTextNode(p.depot ? p.id + " · " + p.depot : p.id));
      top.append(idWrap, renderStageDots(p.stage_dots, p.state));

      const title = mk("div", "parcel-title", p.title || p.id);
      const st = parcelStatusParts(p);
      const bottom = mk("div", "parcel-status");
      bottom.append(mk("span", "parcel-status-left" + (st.leftCls ? " " + st.leftCls : ""), st.left));
      if (st.tag) bottom.append(mk("span", st.tagCls, st.tag));

      card.append(top, title, bottom);
      card.addEventListener("click", () => {
        haptic?.selectionChanged();
        openDetail(p.id);
      });
      list.append(card);
    }
  }

  function stopLabel(s) {
    if (s.attempt > 1) return tr("mini.attempt", { stage: s.stage, n: s.attempt });
    return s.stage;
  }

  function renderDetail() {
    const box = el("screen-detail");
    box.replaceChildren();
    const d = state.detail;
    if (!d) {
      box.append(mk("div", "empty-card", tr("mini.loading")));
      el("detail-eta").hidden = true;
      el("btn-open-ask").hidden = true;
      return;
    }

    const etaEl = el("detail-eta");
    if (d.eta) {
      etaEl.textContent = tr("mini.eta", { value: d.eta });
      etaEl.hidden = false;
    } else if (d.late) {
      etaEl.textContent = d.late;
      etaEl.hidden = false;
    } else {
      etaEl.hidden = true;
    }

    const head = mk("div", "detail-head" + (d.state === "wait" ? " attention-wait" : d.state === "fault" ? " attention-fault" : ""));
    const meta = mk("div", "detail-meta");
    meta.append(mk("i", "dot " + (d.state || "idle")));
    const metaParts = [d.id, d.depot, d.revision ? "rev " + d.revision.slice(0, 6) : ""].filter(Boolean);
    meta.append(document.createTextNode(metaParts.join(" · ")));
    head.append(meta, mk("h2", "", d.title || d.id));

    if (d.asks?.length) {
      const ask = d.asks[0];
      const banner = mk("div", "ask-banner");
      const aMeta = [tr("mini.ask_label", { n: ask.ask }), ask.asker].filter(Boolean).join(" · ");
      banner.append(mk("div", "ask-banner-meta", aMeta));
      if (ask.question) banner.append(mk("div", "", ask.question));
      head.append(banner);
    }
    box.append(head);

    const timeline = mk("div", "timeline");
    const stops = d.stops || [];
    for (let i = 0; i < stops.length; i++) {
      const s = stops[i];
      const last = i === stops.length - 1;
      const row = mk("div", "stop");

      const rail = mk("div", "rail-col");
      let nodeCls = "rail-node ";
      if (s.status === "current") nodeCls += "now-" + (s.tone || "idle");
      else if (s.status === "upcoming") nodeCls += "upcoming";
      else if (s.tone === "fault") nodeCls += "fault";
      else nodeCls += "done";
      rail.append(mk("i", nodeCls));
      if (!last) {
        const dotted = s.status === "current" || s.status === "upcoming";
        rail.append(mk("div", "rail-line" + (dotted ? " dotted" : "")));
      }

      const body = mk("div", "stop-body");
      const dur = fmtDur(s.duration_sec);
      if (s.status === "upcoming") {
        const line = mk("div", "stop-line upcoming-txt");
        line.append(mk("strong", "", s.stage), mk("span", "stop-mono", s.terminal ? tr("mini.final_stop") : tr("mini.upcoming")));
        body.append(line);
      } else if (s.status === "current") {
        const line = mk("div", "stop-line");
        const right = [s.model, dur].filter(Boolean).join(" · ");
        line.append(mk("strong", "", stopLabel(s)), mk("span", "stop-mono", right));
        body.append(line);
        const card = buildStopDetails(s, true);
        if (card) body.append(card);
      } else {
        const hasDetails = Boolean(s.error || (s.notes && s.notes.length));
        const btn = mk("button", "stop-toggle");
        btn.type = "button";
        btn.setAttribute("aria-expanded", "false");
        const line = mk("div", "stop-line");
        const caret = mk("span", "", " ▸");
        const rightText = [s.model, dur, s.outcome].filter(Boolean).join(" · ");
        const mono = mk("span", "stop-mono", rightText);
        mono.append(caret);
        line.append(mk("strong", "", stopLabel(s)), mono);
        btn.append(line);
        const details = buildStopDetails(s, false) || mk("div", "stop-card", tr("mini.no_notes"));
        details.hidden = true;
        btn.addEventListener("click", () => {
          const open = details.hidden;
          details.hidden = !open;
          btn.setAttribute("aria-expanded", String(open));
          caret.textContent = open ? " ▾" : " ▸";
          if (hasDetails) haptic?.selectionChanged();
        });
        body.append(btn, details);
      }

      row.append(rail, body);
      timeline.append(row);
    }
    box.append(timeline);

    const openAskBtn = el("btn-open-ask");
    openAskBtn.hidden = !(d.asks && d.asks.length > 0);
    openAskBtn.disabled = false;
    openAskBtn.textContent = tr("mini.open_ask");
  }

  function buildStopDetails(s, alwaysCard) {
    const notes = s.notes || [];
    if (!s.error && !notes.length && !alwaysCard) return null;
    if (!s.error && !notes.length) return null;
    const card = mk("div", "stop-card");
    if (s.error) card.append(mk("div", "stop-err", s.error));
    for (const n of notes) {
      const p = mk("div", "stop-note");
      if (n.author) p.append(mk("span", "stop-note-author", n.author));
      p.append(document.createTextNode(n.text));
      card.append(p);
    }
    return card;
  }

  async function loadHome() {
    try {
      state.home = await api("/mini/api/home");
      renderChips();
      renderParcels();
    } catch {
      const list = el("screen-parcels");
      list.replaceChildren(mk("div", "empty-card", tr("mini.unavailable")));
    }
  }

  async function openDetail(id) {
    state.detailID = id;
    state.detail = null;
    syncNav();
    renderDetail();
    try {
      const data = await api("/mini/api/beads/" + encodeURIComponent(id));
      if (state.detailID !== id) return;
      state.detail = data;
      renderDetail();
    } catch {
      if (state.detailID !== id) return;
      el("screen-detail").replaceChildren(mk("div", "empty-card", tr("mini.unavailable")));
    }
  }

  async function onOpenAsk() {
    const d = state.detail;
    if (!d || !d.asks?.length) return;
    const btn = el("btn-open-ask");
    btn.disabled = true;
    btn.textContent = tr("mini.opening_ask");
    try {
      await api("/mini/api/beads/" + encodeURIComponent(d.id) + "/open-ask", {
        method: "POST",
        body: { card_id: d.asks[0].card_id },
      });
      haptic?.notificationOccurred("success");
      webApp?.close();
    } catch {
      haptic?.notificationOccurred("error");
      btn.disabled = false;
      btn.textContent = tr("mini.open_ask");
      showToast(tr("mini.open_ask_failed"));
    }
  }

  function onAskYardmaster() {
    const id = state.detailID;
    if (!id) return;
    haptic?.impactOccurred("light");
    const prefill = id + " ";
    if (state.botUsername && webApp?.openTelegramLink) {
      webApp.openTelegramLink("https://t.me/" + encodeURIComponent(state.botUsername) + "?text=" + encodeURIComponent(prefill));
      return;
    }
    if (navigator.clipboard?.writeText) {
      navigator.clipboard.writeText(prefill).then(
        () => showToast(tr("mini.copied", { id })),
        () => showToast(prefill.trim())
      );
      return;
    }
    showToast(prefill.trim());
  }

  el("tab-parcels").addEventListener("click", () => {
    if (state.tab !== "parcels") {
      state.tab = "parcels";
      haptic?.selectionChanged();
      syncNav();
    }
  });
  el("tab-lines").addEventListener("click", () => {
    if (state.tab !== "lines") {
      state.tab = "lines";
      haptic?.selectionChanged();
      syncNav();
    }
  });
  el("back-btn").addEventListener("click", () => {
    haptic?.selectionChanged();
    goBack();
  });
  el("refresh-btn").addEventListener("click", () => {
    haptic?.impactOccurred("light");
    loadHome();
  });
  el("btn-open-ask").addEventListener("click", onOpenAsk);
  el("btn-ask-ym").addEventListener("click", onAskYardmaster);

  backButton?.onClick(goBack);
  backButton?.hide();
  webApp?.ready();
  webApp?.expand();

  const initData = webApp?.initData;
  if (!initData) return;

  state.initData = initData;
  el("open-telegram").hidden = true;
  api("/mini/api/bootstrap")
    .then(({ lang, strings, yard, bot_username }) => {
      state.strings = strings || {};
      state.yard = yard || "";
      state.botUsername = bot_username || "";
      if (lang) document.documentElement.lang = lang;
      for (const label of document.querySelectorAll("[data-text]")) {
        const text = state.strings[label.dataset.text];
        if (typeof text === "string") label.textContent = text;
      }
      if (state.strings["mini.title"]) document.title = state.strings["mini.title"];
      el("status").hidden = true;
      el("app").hidden = false;
      syncNav();
      return loadHome();
    })
    .catch(() => {
      el("unavailable").hidden = false;
    });
})();
