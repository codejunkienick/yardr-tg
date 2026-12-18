// Run from the depot root. The browser has no debugging port or network route.
import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { once } from "node:events";
import {
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { homedir } from "node:os";
import { parseArgs } from "node:util";
import { fixtures, install, now, themes } from "./fixtures.mjs";

const {
  values: { base, suite },
} = parseArgs({
  options: {
    base: { type: "string" },
    suite: { type: "string", default: "all" },
  },
});
const suites = { parcels, reader, inbox, lines };
assert.match(base, /^[0-9a-f]{40}$/);
assert(suite === "all" || Object.hasOwn(suites, suite));
const git = (...args) =>
  execFileSync("git", args, { encoding: "utf8", maxBuffer: 8 << 20 });
const head = git("rev-parse", "HEAD").trim();
const out = `${homedir()}/.cache/yardr-tg-miniapp-demo/${head}`;
mkdirSync(out, { recursive: true });
const profile = mkdtempSync("/tmp/tg-");
const browser = spawn(
  "/usr/sbin/chromium",
  [
    "--headless",
    "--remote-debugging-pipe",
    `--user-data-dir=${profile}`,
    "--no-first-run",
    "--disable-background-networking",
    "--disable-component-update",
    "--disable-sync",
    "--hide-scrollbars",
    "--no-proxy-server",
    "--host-resolver-rules=MAP * ~NOTFOUND",
    "--disable-gpu",
    "about:blank",
  ],
  {
    cwd: profile,
    env: { HOME: profile, PATH: "/usr/bin:/bin", LANG: "C.UTF-8" },
    stdio: ["ignore", "ignore", "ignore", "pipe", "pipe"],
  },
);
const stopped = once(browser, "exit");
let seq = 0,
  sessionId,
  buffer = "",
  html,
  sdk,
  blocked = 0;
const pending = new Map();
function send(method, params = {}) {
  const id = ++seq;
  return new Promise((resolve, reject) => {
    const timeout = setTimeout(
      () => reject(new Error(`Timeout: ${method}`)),
      10000,
    );
    pending.set(id, (msg) => {
      clearTimeout(timeout);
      if (msg.error) reject(new Error(method));
      else resolve(msg.result);
    });
    browser.stdio[3].write(
      `${JSON.stringify({ id, method, params, sessionId })}\0`,
    );
  });
}
const origin = "https://demo.invalid/mini";
browser.stdio[4].setEncoding("utf8").on("data", (chunk) => {
  const parts = (buffer + chunk).split("\0");
  buffer = parts.pop();
  for (const raw of parts) {
    const msg = JSON.parse(raw);
    pending.get(msg.id)?.(msg);
    pending.delete(msg.id);
    if (msg.method !== "Fetch.requestPaused") continue;
    const {
      requestId,
      request: { url, method },
    } = msg.params;
    const mock =
      method === "GET" &&
      (url === origin
        ? ["text/html", html]
        : url === "https://telegram.org/js/telegram-web-app.js"
          ? ["text/javascript", sdk]
          : url === "https://demo.invalid/favicon.ico"
            ? ["image/x-icon", ""]
            : null);
    if (!mock) {
      blocked++;
      void send("Fetch.failRequest", {
        requestId,
        errorReason: "BlockedByClient",
      });
      continue;
    }
    void send("Fetch.fulfillRequest", {
      requestId,
      responseCode: 200,
      responseHeaders: [
        { name: "Content-Type", value: `${mock[0]}; charset=utf-8` },
      ],
      body: Buffer.from(mock[1]).toString("base64"),
    });
  }
});
async function dom(code) {
  const { result, exceptionDetails } = await send("Runtime.evaluate", {
    expression: `(async()=>{const q=s=>document.querySelector(s); ${code}})()`,
    awaitPromise: true,
    returnByValue: true,
  });
  assert(!exceptionDetails, `DOM check failed: ${code}`);
  return result.value;
}
const wait = (condition) =>
  dom(
    `for(let i=0;i<180;i++){if(${condition})return;await new Promise(requestAnimationFrame)}throw Error()`,
  );
const click = (selector) => dom(`q('${selector}').click()`);
const files = [];
let textContrast = 21,
  focusContrast = 21;
let prefix, width, height, before;
async function size(w, h) {
  width = w;
  height = h;
  await send("Emulation.setDeviceMetricsOverride", {
    width,
    height,
    deviceScaleFactor: 1,
    mobile: false,
  });
}
async function launch(mode = "queue") {
  const { scheme, lang, strings, insets } = scenario;
  sdk = `(${install})(${JSON.stringify({ scheme, colors: themes[scheme], now, lang, strings, mode, data: fixtures(lang), insets })})`;
  await send("Page.navigate", { url: origin });
  await wait(
    `window.demo?.mode==='${mode}' && q('${mode === "queue" ? ".parcel" : mode === "loading" ? ".rows .empty-card" : ".status p"}')`,
  );
}
async function shot(name, selector) {
  await wait(`q('${selector}')?.getClientRects().length`);
  await dom(
    "await document.fonts.ready;await Promise.all(document.getAnimations().filter(a=>a.playState==='running' && a.effect.getTiming().iterations===1).map(a=>a.finished.catch(()=>{})));await new Promise(r=>requestAnimationFrame(()=>requestAnimationFrame(r)))",
  );
  assert.equal(
    blocked + (await dom("return demo.blocked+demo.writes.length")),
    0,
  );
  if (!before) {
    const issues =
      await dom(`return [...document.querySelectorAll('main, nav, button, .reader a, .reader textarea, .rows, .feed, .reading, .sheet, .guard, .trust, .reader-body, dialog, .toolbar, .ask-banner')].filter(el=>{
    const r=el.getBoundingClientRect();
    return r.width && (el.scrollWidth>el.clientWidth+1 || (el.matches('button, .reader a, .reader textarea') && (r.width<44 || r.height<44 || r.left<0 || r.right>innerWidth+1)));
   }).map(el=>el.className)`);
    assert.deepEqual(issues, [], `${prefix} ${name} ${issues}`);
    const [text, focus, ...info] = await dom(`return (${viewContrast})()`);
    textContrast = Math.min(textContrast, text);
    focusContrast = Math.min(focusContrast, focus);
    assert(
      text >= 4.5 && focus >= 3,
      `${prefix} ${name} contrast ${text} / ${focus} ${info}`,
    );
  }
  const path = `${out}/${prefix}-${name}.png`;
  const png = Buffer.from(
    (await send("Page.captureScreenshot")).data,
    "base64",
  );
  assert.equal(png.readUInt32BE(16), width);
  assert.equal(png.readUInt32BE(20), height);
  writeFileSync(path, png);
  files.push(path);
}

const key = (key) =>
  send("Input.dispatchKeyEvent", {
    type: "keyDown",
    key,
    windowsVirtualKeyCode: key === "Escape" ? 27 : 0,
  });
const turn = () =>
  dom(
    `[...document.querySelectorAll('.fbtn')].find(b=>b.textContent.includes(${JSON.stringify(scenario.strings["mini.chip.your_turn"])})).click()`,
  );
async function parcels() {
  const spot = ![390, 1280].includes(width);
  if (!spot)
    for (const mode of ["launch", "unavailable", "loading"]) {
      await launch(mode);
      await shot(mode, mode === "loading" ? ".rows .empty-card" : ".status p");
    }
  await launch();
  if (width === 320)
    await dom("document.documentElement.style.fontSize='125%'");
  // A nonzero global transition can leave the previous theme’s ink on a new surface at launch.
  if (!before)
    assert.equal(
      await dom("return getComputedStyle(q('.parcels h1')).transitionDuration"),
      "0s",
    );
  await shot("queue", ".parcel");
  assert.equal(
    await dom(
      "return document.querySelectorAll('main').length===1 && !q('.reader')",
    ),
    true,
  );
  if (!spot) {
    await dom("q('.parcel').focus()");
    await key("ArrowDown");
    await shot("focus", ".parcel:nth-of-type(2):focus");
    await key("?");
    await shot("help", "dialog[open]");
    if (before) await click(".keyhelp button");
    else await dom("demo.back()");
    await wait("!q('dialog')");
    if (await dom("return !!q('.sort-chooser')")) await click(".sort-chooser");
    await shot("sort", ".sortopts");
    if (!before) {
      await key("Escape");
      await wait("q('.sort-chooser:focus') && !q('.sortopts')");
      await click(".sort-chooser");
    }
    await click(".sortopts button:last-child");
    await shot("eta", ".parcel[data-id=mx-105]:first-of-type");
    if (await dom("return !!q('.sort-chooser')")) await click(".sort-chooser");
    await click(".sortopts button");
  }
  await turn();
  await wait("document.querySelectorAll('.parcel').length===3");
  if (!spot) await shot("your-turn", ".k-parked");
  await click(".parcel");
  await shot("decision", ".ask-opt-consequence");
  if (scenario.lang === "ru") await wait("q('.ask-weighty')");
  if (!before && width === 820) {
    await dom("demo.reader=q('.ask-question')");
    await size(821, height);
    await wait("q('.split .snapshot') && demo.reader===q('.ask-question')");
    await size(820, height);
    await wait("!q('.parcels') && demo.reader===q('.ask-question')");
  }
  await dom("demo.back()");
  await wait("document.activeElement.dataset.id==='mx-101' && !q('.reader')");
  await click(".parcel");
  await wait("q('.ask-wait')");
  assert.equal(await dom("return demo.writes.length+demo.blocked"), 0);
  await dom("demo.tap=true;q('.ask-wait').click()");
  await wait("demo.closed");
  assert.deepEqual(await dom("return demo.writes"), ["/beads/mx-101/open-ask"]);
  const reads = await dom("return demo.reads");
  for (const path of ["/bootstrap", "/home", "/events", "/beads/mx-101"])
    assert(reads.includes(path));
  console.log(prefix, reads.length, "GET, 0 POST before tap, 1 open-ask");
  if (spot) return;
  await launch();
  const refresh = async (mode) => {
    await dom(`demo.mode='${mode}';q('.icon-btn').click()`);
  };
  if (!before) {
    if (width === 390) {
      await dom(
        "q('.parcel:last-child').focus();demo.offset=q('.rows').scrollTop",
      );
      await click(".parcel:last-child");
      await wait("q('.detail-head')");
      await dom("demo.back()");
      await wait(
        "demo.offset>0 && q('.parcel:last-child:focus') && q('.rows').scrollTop===demo.offset",
      );
    }
    await click(".tab:nth-child(2)");
    await wait("q('.inbox-shell .empty-state')");
    await click(".sources-bar");
    await wait("q('dialog[open]')");
    await dom("demo.back()");
    await wait("q('.sources-bar:focus') && !q('dialog')");
    await click(".tab:nth-child(3)");
    await wait("q('.section-btn') && !q('.inbox-shell')");
    await click(".tab:nth-child(2)");
    await wait("q('.inbox-shell')");
    await dom("demo.back()");
    await wait("q('.tab:nth-child(2):focus') && q('.parcel')");
    assert.equal(
      await dom("return demo.reads.filter(p=>p.startsWith('/inbox')).length"),
      2,
    );
  }
  await dom("document.activeElement.blur()");
  await refresh("offline");
  await shot("offline", ".banner button");
  await dom("demo.mode='queue';q('.banner button').click()");
  await wait("!q('.banner') && q('.parcel')");
  await refresh("empty");
  await shot("empty", ".rows .empty-card");
  await turn();
  await refresh("partial");
  await shot("partial", ".partial-banner");
  await refresh("queue");
  await wait("q('.parcel') && !q('.partial-banner')");
  await refresh("expired");
  await shot("expired", ".banner");
  assert.equal(
    await dom("return q('.banner').textContent.trim()"),
    scenario.strings["mini.session_expired"],
  );
}
// Measure computed ink on opaque chrome. Photo overlays and the two-tone
// handle need visual inspection against the actual images.
function viewContrast() {
  const luminance = (rgb) => {
    const [r, g, b] = rgb.match(/\d+/g).map((n) => {
      const x = Number(n) / 255;
      return x <= 0.04045 ? x / 12.92 : ((x + 0.055) / 1.055) ** 2.4;
    });
    return 0.2126 * r + 0.7152 * g + 0.0722 * b;
  };
  function ratio(ink, el) {
    let bg = getComputedStyle(el).backgroundColor;
    while (bg === "rgba(0, 0, 0, 0)" && el.parentElement) {
      el = el.parentElement;
      bg = getComputedStyle(el).backgroundColor;
    }
    if (bg.startsWith("rgba")) return 21;
    const a = luminance(ink),
      b = luminance(bg);
    return (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05);
  }
  let text = 21,
    focus = 21;
  for (const el of document.querySelectorAll("#app *")) {
    if (!el.getClientRects().length) continue;
    const css = getComputedStyle(el);
    if (
      el.matches("textarea") ||
      [...el.childNodes].some(
        (node) => node.nodeType === 3 && node.textContent.trim(),
      )
    ) {
      text = Math.min(text, ratio(css.color, el));
      if (text < 4.5) return [text, focus, el.tagName, el.className];
    }
    if (el.matches(":focus-visible") && css.outlineStyle !== "none")
      focus = Math.min(focus, ratio(css.outlineColor, el.parentElement));
  }
  return [text, focus];
}

async function reader() {
  await launch();
  if (width === 320)
    await dom("document.documentElement.style.fontSize='125%'");
  const open = async (variant) => {
    await dom(`demo.variant='${variant}';q('.parcel[data-id=mx-101]').click()`);
    await wait("q('.detail-head')");
    if (!before) await wait("q('.reader-bar .note-trigger')");
  };
  const back = async () => {
    await dom("demo.back()");
    await wait("!q('.reader')");
  };
  const view = async (name, selector, block = "start") => {
    await wait(`q('${selector}')`);
    await dom(`q('${selector}').scrollIntoView({block:'${block}'})`);
    await shot(name, selector);
  };
  const refresh = () => click(".reader-bar .icon-btn, .tabbar .icon-btn");
  const input = (selector, value) =>
    dom(
      `const el=q('${selector}');el.focus();el.value=${JSON.stringify(value)};el.dispatchEvent(new Event('input',{bubbles:true}))`,
    );
  const ru = scenario.lang === "ru";
  const keyboard = async (show) => {
    if (width > 390) return;
    await dom(
      show
        ? `
      const kb=document.createElement("div");
      kb.id="demo-keyboard";
      kb.style.cssText="position:fixed;z-index:99;inset:auto 0 0 0;height:270px;display:grid;place-content:center;gap:10px;background:var(--surface-2);color:var(--text);font:16px system-ui";
      for(const row of ${JSON.stringify(ru ? ["йцукенгшщзх", "фывапролдж", "ячсмитьбю", " "] : ["qwertyuiop", "asdfghjkl", "zxcvbnm", " "])}){
        const line=document.createElement("div");line.style="display:flex;justify-content:center;gap:4px";
        for(const letter of row){const cap=document.createElement("span");cap.textContent=letter;cap.style="width:"+(letter===" "?"42":"7")+"vw;padding:10px 0;text-align:center;border-radius:5px;background:var(--surface)";line.append(cap)}
        kb.append(line);
      }
      (q("dialog[open]")||document.body).append(kb);
      Object.defineProperty(visualViewport,"height",{value:innerHeight-270,configurable:true});
      visualViewport.dispatchEvent(new Event("resize"));
    `
        : `q("#demo-keyboard").remove();delete visualViewport.height;visualViewport.dispatchEvent(new Event("resize"))`,
    );
  };

  await open("");
  await shot("single", ".ask-wait");
  if (!before)
    await wait(
      "!q('.ask-open-btn') && document.querySelectorAll('.reader .telegram-action').length===1",
    );
  await back();
  await open("multiple");
  await shot("weighty", ".ask-weighty");
  await view(
    "multiple",
    ".ask-banner:last-of-type .ask-open-btn, .ask-banner + .ask-banner",
    "center",
  );
  if (!before) {
    assert.equal(
      await dom("return document.querySelectorAll('.ask-open-btn').length"),
      2,
    );
    assert.match(await dom("return q('.ask-wait').textContent"), /1/);
  }
  await back();
  await open("defaults");
  await shot("defaults", ".quiet-ask");
  await back();
  await open("work");
  await click(before ? ".actionbar button[aria-expanded]" : ".note-trigger");
  await wait("q('.note-form textarea:focus')");
  await input(
    ".note-form textarea",
    ru ? "Проверьте обложки перед выпуском." : "Check artwork before release.",
  );
  await keyboard(true);
  await shot("note", ".note-send");
  if (!before && width <= 390)
    await wait(
      "q('.note-send').getBoundingClientRect().bottom<=q('.actionbar').getBoundingClientRect().top",
    );
  await keyboard(false);
  await click(".note-actions button");
  await click(".reader-body .actions button:first-child");
  await wait("q('.review-panel textarea') && q('.confirm-btn').disabled");
  await view("review", ".review-panel", "nearest");
  await click(".review-panel .actions button");
  const more = ".reader-body .actions button:last-child";
  await click(more);
  await view("more", ".picker", "nearest");
  await click(".picker button:not(.secondary-btn,.danger-btn)");
  await view("release", ".review-panel", "nearest");
  await click(".review-panel .actions button");
  await click(more);
  await click(".danger-btn");
  await wait("q('.terminal-panel textarea') && q('.confirm-btn').disabled");
  await view("cancel", ".terminal-panel", "nearest");
  if (!before) {
    await input(".terminal-panel textarea", "draft");
    await dom("demo.readerData.work.revision='deaf42'");
    await refresh();
    await wait(
      "!q('.picker') && q('.detail-meta').textContent.includes('deaf42')",
    );
    await dom("demo.readerData.work.revision='ac75df4'");
    await refresh();
    await wait("q('.detail-meta').textContent.includes('ac75df')");
    await click(more);
    await click(".danger-btn");
  }
  await view("children", ".children-card");
  await click(".child-row");
  await wait(
    "q('.detail-meta')?.textContent.includes('mx-201') && !q('.review-panel')",
  );
  await shot("child", ".detail-head");
  if (!before) await wait("q('.note-trigger') && !q('.reader-body .actions')");
  await dom("demo.back()");
  await wait("q('.children-card') && !q('.picker')");
  await view("history", ".timeline-region");
  if (!before)
    await wait(
      "q('.stop[aria-current] .stop-mono').textContent.includes(demo.readerData.work.stops.at(-2).route_name)",
    );
  await click(".gap-btn");
  await wait("q('.gap-btn[aria-expanded=true]')");
  await click(".gap-btn");
  await click(".peek-toggle");
  await view("worker", ".peek-card .term-screen", "center");
  if (!before) {
    await click(".peek-danger");
    await wait("q('.interrupt-arm')");
    await dom("demo.readerData.screen.session='replacement'");
    await click(".peek-actions button:nth-child(2)");
    await wait(
      "!q('.interrupt-arm') && q('.peek-meta').textContent.includes('replacement')",
    );
    await click(".peek-danger");
    await dom("demo.ended=true");
    await click(".peek-actions button:nth-child(2)");
    await wait("!q('.peek-danger') && !q('.term-screen') && q('.peek-status')");
  }
  await click(".peek-toggle");
  await view("evidence", ".evidence-region");
  if (!before)
    await wait(
      "q('.kept-pages')?.textContent.includes('catalog-preview.html') && q('.kept-pages').textContent.includes('album-artwork.html') && !q('.kept-pages a, .kept-pages iframe')",
    );
  await dom("q('#media-heading').scrollIntoView()");
  await wait("q('.tile:first-child .state')");
  await dom("q('.tile:last-child').scrollIntoView({block:'end'})");
  await wait(
    "q('.tile[data-i=\"1\"] img')?.naturalWidth && q('.tile[data-i=\"2\"] img')?.naturalWidth && q('.tile video')?.readyState>=1",
  );
  await view("gallery", "#media-heading");
  await dom("demo.recovered=true;q('.tile').click()");
  await wait("q('.tile img')?.naturalWidth && q('.tile:first-child img')");
  await click('.tile[data-i="1"]');
  await wait("q('dialog img')?.naturalWidth");
  await dom(
    "q('dialog img').dispatchEvent(new MouseEvent('dblclick',{bubbles:true,clientX:innerWidth/2,clientY:innerHeight/2}))",
  );
  await shot("zoom", ".reset-btn");
  await key("0");
  await wait("!q('.reset-btn')");
  await click(".note-btn");
  await click(".chip-btn");
  await wait("q('.feedback-sheet textarea:focus')?.value");
  await keyboard(true);
  await shot("feedback", ".feedback-sheet");
  if (!before && width <= 390)
    await wait(
      "q('.sheet-send').getBoundingClientRect().bottom<=visualViewport.height",
    );
  await keyboard(false);
  await dom("demo.back()");
  await wait("q('.note-btn:focus')");
  await key("Escape");
  await wait("!q('dialog') && q('.tile:focus')");
  await dom("await new Promise(requestAnimationFrame)");
  await click('.tile[data-i="3"]');
  await wait("q('dialog video[controls]')?.readyState>=2");
  await shot("video", "dialog video");
  await dom("demo.back()");
  await wait("!q('dialog')");
  await click(".heading-row .primary");
  await wait(
    "q('.layer-before')?.naturalWidth && q('.layer-after')?.naturalWidth",
  );
  await dom("q('.divider').focus()");
  await key("ArrowRight");
  await shot("slider", '.divider[aria-valuenow="55"]');
  await click(".mode-btn:last-child");
  await shot("side", ".two-up img");
  await dom("demo.back()");
  await wait("!q('dialog') && q('.heading-row .primary:focus')");
  await click(".heading-row .action-btn:last-child");
  await click('.tile[data-i="1"]');
  await view("selection", "#media-heading");
  await click('.tile[data-i="2"]');
  await wait("q('.divider')");
  if (!before) {
    await dom("demo.readerData.work.media.splice(1,1)");
    await refresh();
    await wait("!q('dialog') && q('.tile[data-i=\"1\"]:focus')");
  }
  assert.equal(await dom("return demo.writes.length + demo.blocked"), 0);
  console.log(prefix, "reader, 0 POST");
}

async function inbox() {
  await launch();
  if (width === 320)
    await dom("document.documentElement.style.fontSize='125%'");
  await dom("demo.mail='mine'");
  await click(before ? ".inbox-btn" : ".tab:nth-child(2)");
  const row = (id) => `[data-inbox-key="${id}"]`;
  const open = async (id) => {
    await wait(`q('${row(id)}')`);
    await dom(
      `const b=q('${row(id)}');b.scrollIntoView({block:'nearest'});b.focus({preventScroll:true});b.click()`,
    );
    await wait("q('.reading article')");
  };
  const close = async (id) => {
    if (width >= 821) await click(".panel .close-btn");
    else await dom("demo.back()");
    await wait(`!q('.reading article') && q('${row(id)}:focus')`);
  };
  const refresh = async (mode) => {
    await dom(`demo.mail='${mode}'`);
    await click(".head-tools .icon-btn, .tabbar .icon-btn");
  };
  await shot("mine", row("ask"));
  if (!before)
    await dom(
      "const feed=q('.feed');feed.scrollTop=feed.scrollHeight;if(q('.entry:last-child').getBoundingClientRect().bottom>q('.sources-bar').getBoundingClientRect().top)throw Error();feed.scrollTop=0",
    );
  if (!before)
    await wait(
      "q('.inbox-head h1').clientHeight < 48 && q('.feed').clientHeight > 240",
    );
  await open("ask");
  await shot("ask", ".next-btn:enabled");
  await close("ask");
  await click(".filters:not(.scopes) button:nth-child(2)");
  await shot("internal", row("mail"));
  await click(".filters:not(.scopes) button:last-child");
  await shot("external", row("checks"));
  for (const id of ["checks", "review", "alert"]) {
    await open(id);
    await shot(id, ".timeline");
    await close(id);
  }
  await open("peer");
  await shot("untrusted", ".article .guard");
  assert.equal(await dom("return !!q('.reading a, .reading button')"), false);
  await close("peer");
  await click(".filters:not(.scopes) button:first-child");
  await dom("q('.sources-bar').focus()");
  await click(".sources-bar");
  await shot("sources", "dialog[open] .icon-btn:focus");
  await dom("demo.back()");
  await wait("q('.sources-bar:focus') && !q('dialog')");
  await click(".scopes button:last-child");
  await shot("crew", row("topic"));
  if (!before) await wait("!q('.sources-bar')");
  await open("topic");
  await shot("conversation", ".quote.gone");
  if (!before)
    await wait("q('.topic .kept-page')?.textContent.includes('covers.html')");
  await click("button.quote");
  await shot("quote", ".msg:first-child:focus");
  if (!before && width === 820) {
    await dom("demo.message=q('.msg')");
    await size(821, height);
    await wait("q('.entry[aria-current]') && demo.message===q('.msg')");
    await size(820, height);
    await wait("!q('.entry') && demo.message===q('.msg')");
  }
  await close("topic");
  await click(".scopes button:first-child");
  await wait(`q('${row("ask")}')`);
  await refresh("offline");
  await wait("q('.banner')");
  await open("ask");
  await dom("q('.actions .info').scrollIntoView({block:'nearest'})");
  await shot("unavailable-action", ".next-btn:disabled");
  await close("ask");
  await refresh("partial");
  await shot("partial", ".partial-alert");
  await refresh("limited");
  await shot("limited", ".limited-note");
  await refresh("empty");
  await shot("empty", ".empty-state");
  await refresh("expired");
  await wait("!q('.filters')");
  await shot("expired", ".empty-state");
  console.log(prefix, "Inbox, 0 POST");
}

async function lines() {
  await launch();
  if (width === 320)
    await dom("document.documentElement.style.fontSize='125%'");
  const refresh = () => click(".topbar .icon-btn, .tabbar .icon-btn");
  await click(before ? ".tab:nth-child(2)" : ".tab:nth-child(3)");
  await shot("quota", ".quota-head[aria-expanded=true]");
  await click(".quota-head");
  await shot("depots", ".quota-head[aria-expanded=false]");
  if (!before)
    await wait(
      "q('.compute')?.textContent.includes('3') && q('.stage-route').textContent.includes(demo.data.home.lines[0].stages[0].route_name)",
    );
  await click(".backlog-fold");
  await click(".landed-fold");
  const landing = "[data-id=mx-302]";
  await dom(
    `const b=q('${landing}');b.scrollIntoView({block:'center'});b.focus({preventScroll:true});demo.offset=q('main').scrollTop`,
  );
  await shot("folds", landing);
  if (!before) {
    await click(landing);
    await wait("q('.detail-head')");
    await dom("demo.back()");
    await wait(
      `q('${landing}:focus') && q('.backlog-fold[aria-expanded=true]') && q('.quota-head[aria-expanded=false]') && q('main').scrollTop===demo.offset`,
    );
    await dom("demo.data.home.lines[0].landings.shift()");
    await refresh();
    await wait("q('.landed-fold:focus')");
    await dom("demo.data.home.lines[0].landings=[]");
    await refresh();
    await wait("q('.depot:focus')");
  }
  await click(".section-btn:nth-child(2)");
  await shot("crew", ".crew-timers");
  if (!before)
    await wait(
      "q('.crew-row:nth-child(2) .crew-phase.fault') && q('.crew-row:nth-child(3) .crew-phase.wait')",
    );
  await click(".crew-timers");
  await shot("filtered", ".chip-x");
  await click(".timer-row");
  await shot("recurring", ".timer-detail");
  await click("[data-timer=art] button");
  await dom("q('.timer-detail').scrollIntoView({block:'nearest'})");
  await shot("withheld-reason", ".timer-detail");
  await click(".chip-x");
  await wait("!q('.chip') && q('[data-timer=sync]')");
  if (!before) await wait("q('#timers-title:focus')");
  await click("[data-timer=art] button");
  await dom("q('main').scrollTop=0");
  await shot("timers", ".t-left.due");
  await dom("demo.back()");
  await wait("q('.crew-timers:focus')");
  await click(".crew-peek");
  await shot("paused", "#crew-reader .term-screen");
  await wait(
    "!q('#crew-reader a, #crew-reader input, #crew-reader textarea, #crew-reader [contenteditable], .peek-danger, .interrupt-arm')",
  );
  const reads = () =>
    dom("return demo.reads.filter(x=>x.endsWith('/screen')).length");
  assert.equal(await reads(), 1);
  await click(".live-btn");
  await shot("live", ".screen-mode.on");
  await click(".live-btn");
  assert.equal(await reads(), 2);
  const screen = async (mode) => {
    await dom(`demo.screen='${mode}'`);
    await click(".reader-actions .reader-btn");
  };
  await screen("error");
  await shot("stale-screen", ".screen-note.warn");
  await dom("demo.screen='hidden'");
  await click(".screen-note .reader-btn");
  await shot("withheld", ".withheld");
  await wait("!q('.term-screen')");
  await screen("blank");
  await wait("!q('.withheld') && q('.screen-note')");
  await shot("blank", ".screen-note");
  await screen("ready");
  await wait("q('.term-screen')");
  const previous = await reads();
  await dom("demo.data.crew.members[0].line_key='take2'");
  await refresh();
  await shot("ended", ".screen-body .reader-btn");
  await wait(
    "!q('.term-screen, #crew-reader a, #crew-reader input, #crew-reader textarea, .peek-danger, .interrupt-arm')",
  );
  assert.equal(await reads(), previous);
  await click(".screen-body .reader-btn");
  await wait("q('.term-screen') && !q('.screen-mode.on')");
  assert.equal(await reads(), previous + 1);
  await dom("demo.back()");
  await wait("q('.crew-peek:focus') && !q('#crew-reader')");
  await dom(
    "demo.data.crew.partial=true;demo.data.timers.limited=true;demo.data.timers.partial=true",
  );
  await refresh();
  await shot("partial", ".crew-note");
  await dom("demo.offline=true");
  await refresh();
  await shot("stale-crew", ".crew-stale");
  await dom("demo.offline=false");
  await refresh();
  await wait("!q('.crew-stale')");
  await click(".section-btn:last-child");
  await shot("limited", ".timers-note");
  await dom("demo.offline=true;q('.timer-row').focus()");
  await refresh();
  await shot("stale", ".timers-stale");
  await wait("q('.t-left.due')");
  await dom("demo.offline=false;demo.data.timers.items.shift()");
  await refresh();
  await wait("!q('[data-timer=mix]') && q('.timers-rows:focus')");
  assert.equal(await dom("return demo.writes.length + demo.blocked"), 0);
  console.log(prefix, "Lines, 0 POST");
}

let scenario;
try {
  const { targetInfos } = await send("Target.getTargets");
  ({ sessionId } = await send("Target.attachToTarget", {
    targetId: targetInfos.find((t) => t.type === "page").targetId,
    flatten: true,
  }));
  await send("Fetch.enable");
  await send("Emulation.setTimezoneOverride", { timezoneId: "UTC" });
  await send("Emulation.setFocusEmulationEnabled", { enabled: true });
  await send("Emulation.setEmulatedMedia", {
    features: [{ name: "prefers-reduced-motion", value: "reduce" }],
  });
  for (before of [false, true]) {
    const read = (path) =>
      before ? git("show", `${base}:${path}`) : readFileSync(path, "utf8");
    html = read("internal/mini/assets/index.html");
    for (const [name, run] of Object.entries(suites)) {
      if (suite !== "all" && name !== suite) continue;
      for (const scheme of Object.keys(themes))
        for (const [w, h, lang] of [
          [390, 844, "en"],
          [1280, 900, "en"],
          [390, 844, "ru"],
          [1280, 900, "ru"],
          [320, 844, "ru"],
          [820, 900, "ru"],
          [821, 900, "ru"],
        ]) {
          const catalog = JSON.parse(read(`internal/i18n/${lang}.json`));
          scenario = {
            scheme,
            lang,
            insets: lang === "ru",
            strings: Object.fromEntries(
              Object.entries(catalog).filter(([k]) => k.startsWith("mini.")),
            ),
          };
          prefix = `${name}-${before ? "before" : "after"}-${w}x${h}-${scheme}-${lang}`;
          await size(w, h);
          const start = files.length;
          await run();
          const expected = {
            parcels: [390, 1280].includes(w) ? 14 : 2,
            reader: 21,
            inbox: 17,
            lines: 18,
          };
          assert.equal(files.length - start, expected[name], prefix);
        }
    }
  }
  assert.equal(blocked, 0);
  const paths = new Set(files);
  assert.equal(paths.size, files.length);
  for (const file of files) {
    assert(readFileSync(file).length > 0);
    assert(paths.has(file.replace("-after-", "-before-")));
    assert(paths.has(file.replace("-before-", "-after-")));
  }
  writeFileSync(`${out}/${suite}.txt`, `${files.sort().join("\n")}\n`);
  if (textContrast < 21)
    console.log("Minimum contrast", { textContrast, focusContrast });
  console.log(files.length, "PNGs", out);
} finally {
  if (browser.exitCode === null) browser.kill();
  await stopped;
  rmSync(profile, { recursive: true, force: true });
}
