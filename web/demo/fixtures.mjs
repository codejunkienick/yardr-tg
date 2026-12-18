import { inboxData } from "./inbox.mjs";
import { linesData } from "./lines.mjs";
import { readerData } from "./reader.mjs";
// Shared synthetic data. Nothing under demo/ is imported by Vite.
export const now = Date.UTC(2026, 10, 2, 12);
const ago = (minutes) => new Date(now - minutes * 60000).toISOString();
export const themes = {
  light: [
    "#ffffff",
    "#eff3f7",
    "#17263b",
    "#999999",
    "#168acd",
    "#3390ec",
    "#ffffff",
  ],
  dark: [
    "#192532",
    "#101922",
    "#f1f6fc",
    "#a7b9cd",
    "#80c3ff",
    "#77baff",
    "#102132",
  ],
};

export function fixtures(lang) {
  const ru = lang === "ru";
  const parcels = [
    [
      "Catalog",
      ru
        ? "Обработать повторяющиеся треки при импорте"
        : "Handle duplicate tracks on import",
      "Plan",
      18,
      { open_ask: true, ask_number: 1 },
    ],
    [
      "Archives",
      "Restore archived playlists",
      "Review",
      45,
      { held: true, remark: "Awaiting backup" },
    ],
    [
      "Library",
      "Index new releases by artist",
      "Build",
      27,
      { working: true, expected: "6m", eta_rank: 6 },
    ],
    [
      "Studio",
      "Generate waveform previews",
      "Build",
      15,
      { working: true, expected: "13m", eta_rank: 13 },
    ],
    [
      "Player",
      "Keep playback position across devices",
      "Test",
      8,
      { working: true, expected: "3m", eta_rank: 3 },
    ],
    [
      "Search",
      "Match artists with accented names",
      "Review",
      4,
      { working: true, expected: "8m", eta_rank: 8 },
    ],
    [
      "Library",
      "Sort albums by release date",
      "Plan",
      12,
      { default_at: ago(-9) },
    ],
    ["Studio", "Publish the new player", "Decide", 32, { parked_move: true }],
    ["Catalog", "Reconcile credits with the distributor", "Intake", 7, {}],
  ].map(([depot, title, stage, age, flags], i) => ({
    id: `mx-${101 + i}`,
    depot,
    title,
    stage,
    since: ago(age),
    ...flags,
    state: flags.open_ask
      ? "wait"
      : flags.held
        ? "fault"
        : flags.working
          ? "run"
          : "idle",
    stage_dots: {
      total: 6,
      current: ["Intake", "Plan", "Build", "Test", "Review", "Decide"].indexOf(
        stage,
      ),
    },
    filters: {
      in_transit: true,
      moving: !!flags.working,
      held: !!flags.held,
      your_turn: !!(flags.open_ask || flags.parked_move || flags.default_at),
    },
  }));
  const counts = {
    in_transit: 9,
    moving: 4,
    held: 1,
    your_turn: 3,
    blocking_asks: 1,
  };
  const { lines, quota, crew, timers, output } = linesData(ru, ago, parcels);
  const compute = { held: 3, waiting: 2 };
  const home = { yard: "Music", counts, parcels, lines, quota, compute };
  const empty = {
    yard: home.yard,
    counts: Object.fromEntries(Object.keys(counts).map((k) => [k, 0])),
    parcels: [],
  };
  const detail = {
    ...parcels[0],
    status: "open",
    revision: "ac75df4",
    asks: [
      {
        card_id: "demo-card",
        ask: 1,
        asker: "Catalog",
        weighty: ru,
        weight_lines: ru
          ? ["После замены восстановить локальные теги нельзя."]
          : [],
        question: ru
          ? "Что делать, если трек уже есть в библиотеке?"
          : "What should happen when a track is already in the library?",
        why: ru
          ? "При импорте найдено 24 совпадения. У некоторых треков свои теги."
          : "The latest import found 24 matches. Some tracks have custom tags.",
        options: [
          {
            number: 1,
            label: ru ? "Пропустить дубликаты" : "Skip duplicates",
            recommended: true,
            consequence: ru
              ? "Сохранить аудио и теги. Импортировать только новые треки."
              : "Keep the existing audio and tags. Import only new tracks.",
          },
          {
            number: 2,
            label: ru
              ? "Заменить существующие треки"
              : "Replace existing tracks",
            consequence: ru
              ? "Использовать аудио и теги из файла, перезаписав локальные изменения."
              : "Use the imported audio and tags, overwriting local edits.",
          },
        ],
      },
    ],
    stops: [
      {
        stage: "Intake",
        attempt: 1,
        status: "completed",
        tone: "done",
        duration_sec: 120,
      },
      { stage: "Plan", attempt: 1, status: "current", tone: "wait" },
      { stage: "Build", attempt: 1, status: "upcoming" },
    ],
  };
  return {
    home,
    crew,
    timers,
    output,
    empty,
    detail,
    inbox: inboxData(ru, ago),
    reader: readerData(detail, lang, ago),
    // Two seconds of synthetic color bars, VP8 in a WebM container.
    clip: "GkXfo59ChoEBQveBAULygQRC84EIQoKEd2VibUKHgQJChYECGFOAZwH/////////EU2bdKtNu4tTq4QVSalmU6yBoU27i1OrhBZUrmtTrIHLTbuMU6uEElTDZ1OsggEZ7AEAAAAAAABoAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAVSalmpSrXsYMPQkBNgIxMYXZmNjMuMS4xMDJXQYxMYXZmNjMuMS4xMDIWVK5rya4BAAAAAAAAQNeBAXPFiKls/skoGf4ynIEAIrWcg3VuZIiBAIaFVl9WUDiDgQEj44OEHc1lAOCRsIIBQLqBtJqBAlWwhFW5gQESVMNn1nNzn2PAgGfImUWjh0VOQ09ERVJEh4xMYXZmNjMuMS4xMDJzc7FjwItjxYipbP7JKBn+MmfIoEWjh0VOQ09ERVJEh5NMYXZjNjMuMS4xMDIgbGlidnB4H0O2dUEV54EAo0DRgQAAgNASAJ0BKkABtAAARwiFhYiFhIgCAgMgdQv4D+KumB/AGVAbj/u1X9AQzSp8ENVSa7iHVUmu4h1VJruIdVSa7iHVUmu4h1VJruIdVSa7iHVUmu4h1VJruIdVSa7iHVUmu4h1VJruIdVNhVyzq5UpBVo8PeI3lx9jrKJczahcNVSa7iHVUmu4h1VJruIdVSa7iHVUmu4h1VJruIdVSa7iG8D+/udXitRBZvDW5znOfsub//w4iY5/4HxuikMZVnIBX8BRF5oPgfG4yrxlWACjnYEB9ACxAgAFEKwAGAAYWC/0AAiABDNfrXJPlYAAo52BA+gAsQIABRCsABgAGFgv9AAIgAQzX61yT5WAAB9DtnWj54IF3KOdgQAAALECAAUQrAAYABhYL/QACIAEM1+tck+VgAA=",
  };
}

// Runs in the intercepted SDK response. No real Telegram session or transport.
export function install({
  scheme,
  colors,
  now,
  lang,
  strings,
  mode,
  data,
  insets,
}) {
  const style = document.documentElement.style;
  const themeParams = {};
  [
    "bg_color",
    "secondary_bg_color",
    "text_color",
    "hint_color",
    "accent_text_color",
    "button_color",
    "button_text_color",
  ].forEach((key, i) => {
    themeParams[key] = colors[i];
    style.setProperty(`--tg-theme-${key.replaceAll("_", "-")}`, colors[i]);
  });
  for (const side of ["top", "left", "bottom", "right"])
    style.setProperty(`--tg-safe-area-inset-${side}`, insets ? "12px" : "0px");
  Date.now = () => now;
  const demo = { reads: [], writes: [], blocked: 0, mode };
  window.demo = demo;
  demo.readerData = data.reader;
  demo.data = data;
  window.Telegram = {
    WebApp: {
      themeParams,
      colorScheme: scheme,
      initData: mode === "launch" ? "" : "synthetic",
      ready() {},
      expand() {},
      close() {
        demo.closed = true;
      },
      BackButton: {
        show() {},
        hide() {},
        onClick(fn) {
          demo.back = fn;
        },
        offClick() {},
      },
    },
  };
  const routes = {
    "/bootstrap": { ok: true, lang, strings, yard: "Music", bot_username: "" },
    "/home": data.home,
    "/crew": data.crew,
    "/timers": data.timers,
    "/beads/mx-302": {
      ...data.home.lines[0].landings[0],
      id: "mx-302",
      stage: "Done",
      status: "closed",
      asks: [],
      stops: [],
    },
    "/inbox?scope=mine": { items: [], limited: [], unavailable: [] },
    "/beads/mx-101": data.detail,
    ...Object.fromEntries(
      data.reader.children.map((child) => [
        `/beads/${child.id}`,
        { ...child, asks: [], stops: [] },
      ]),
    ),
    "/beads/mx-109": { ...data.home.parcels.at(-1), asks: [], stops: [] },
  };
  window.fetch = async (url, init = {}) => {
    const path = String(url).slice("/mini/api".length);
    if (
      String(url) === `/mini/api${path}` &&
      init.headers?.get("X-Telegram-Init-Data") === "synthetic"
    ) {
      if ((init.method ?? "GET") === "GET") {
        demo.reads.push(path);
        if (path === "/home" && mode === "loading")
          return new Promise(() => {});
        if (demo.offline && ["/crew", "/timers"].includes(path))
          return Response.json({}, { status: 503 });
        if (path === "/crew/take1/screen" || path === "/crew/take2/screen") {
          if (demo.screen === "error")
            return Response.json({}, { status: 503 });
          const hidden = demo.screen === "hidden";
          return Response.json({
            line_key: path.split("/")[2],
            hidden,
            lines: hidden || demo.screen === "blank" ? "" : data.output,
          });
        }
        if (demo.mail && path.startsWith("/inbox?scope=")) {
          if (demo.mail === "offline" || demo.mail === "expired")
            return Response.json(
              {},
              { status: demo.mail === "offline" ? 503 : 403 },
            );
          const box = data.inbox[path.split("=")[1]];
          if (demo.mail === "empty")
            return Response.json({ items: [], unavailable: [], limited: [] });
          if (demo.mail === "partial")
            return Response.json({
              ...box,
              items: box.items.filter((it) => it.kind !== "ask"),
              unavailable: ["asks"],
            });
          if (demo.mail === "limited")
            return Response.json({ ...box, limited: ["mail", "hooks"] });
          return Response.json(box);
        }
        if (path === "/beads/mx-101" && demo.variant)
          return Response.json(data.reader[demo.variant]);
        if (path === "/beads/mx-101/screen")
          return demo.ended
            ? Response.json({}, { status: 404 })
            : Response.json(data.reader.screen);
        if (path === "/media/mx-101/missing" && !demo.recovered)
          return Response.json({}, { status: 404 });
        if (path === "/media/mx-101/video")
          return new Response(Uint8Array.fromBase64(data.clip), {
            headers: { "Content-Type": "video/webm" },
          });
        if (
          ["before", "after", "missing"].some(
            (name) => path === `/media/mx-101/${name}`,
          )
        ) {
          const warm = path.endsWith("after");
          const art = `<svg xmlns="http://www.w3.org/2000/svg" width="720" height="720" viewBox="0 0 720 720">
            <rect width="720" height="720" fill="${warm ? "#edb87a" : "#84b7bc"}"/>
            <circle cx="410" cy="324" r="181" fill="${warm ? "#f36040" : "#ffe9b6"}"/>
            <path d="M0 467 Q170 343 359 436 T720 390 V720 H0" fill="${warm ? "#a04c40" : "#317687"}"/>
            <path d="M0 487 Q171 561 352 489 T720 465 V720 H0" fill="#183250"/>
            <g font-family="sans-serif" font-weight="bold"><text x="46" y="105" font-size="72" fill="#183250">LOW TIDE</text>
            <text x="48" y="654" font-size="32" letter-spacing="9" fill="#ffefd6">PACIFIC / 08</text></g></svg>`;
          return new Response(art, {
            headers: { "Content-Type": "image/svg+xml" },
          });
        }
        if (path === "/media/mx-101/cover") {
          const art =
            '<svg xmlns="http://www.w3.org/2000/svg" width="400" height="400"><rect width="400" height="400" fill="#153450"/><circle cx="200" cy="200" r="160" fill="#77baff"/></svg>';
          return new Response(art, {
            headers: { "Content-Type": "image/svg+xml" },
          });
        }
        if (path === "/events")
          return new Response(
            new ReadableStream({
              start(c) {
                c.enqueue(new TextEncoder().encode(": ready\n\n"));
                init.signal.addEventListener("abort", () => c.close());
              },
            }),
            { headers: { "Content-Type": "text/event-stream" } },
          );
        if (path === "/bootstrap" && demo.mode === "unavailable")
          return Response.json({}, { status: 403 });
        if (path === "/home") {
          if (demo.mode === "offline" || demo.mode === "expired")
            return Response.json(
              {},
              { status: demo.mode === "offline" ? 503 : 403 },
            );
          if (demo.mode === "empty" || demo.mode === "partial")
            return Response.json({
              ...data.empty,
              moves_unavailable: demo.mode === "partial",
            });
        }
        if (Object.hasOwn(routes, path)) return Response.json(routes[path]);
      } else if (init.method === "POST") {
        demo.writes.push(path);
        if (
          demo.tap &&
          demo.writes.length === 1 &&
          path === "/beads/mx-101/open-ask" &&
          init.body === JSON.stringify({ card_id: "demo-card" })
        )
          return Response.json({ ok: true });
      }
    }
    demo.blocked++;
    throw new Error("Unexpected demo request");
  };
}
