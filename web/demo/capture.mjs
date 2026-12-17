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
const suites = { parcels };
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
    `window.demo?.mode==='${mode}' && q('${mode === "queue" ? ".parcel" : ".status p"}')`,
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
      await dom(`return [...document.querySelectorAll('main, nav, button, .rows, .reader-body, dialog, .toolbar, .ask-banner')].filter(el=>{
    const r=el.getBoundingClientRect();
    return r.width && (el.scrollWidth>el.clientWidth+1 || (el.matches('button') && (r.width<44 || r.height<44 || r.left<0 || r.right>innerWidth+1)));
   }).map(el=>el.className)`);
    assert.deepEqual(issues, [], `${prefix} ${name} ${issues}`);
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

const key = (key) => send("Input.dispatchKeyEvent", { type: "keyDown", key });
const turn = () =>
  dom(
    `[...document.querySelectorAll('.fbtn')].find(b=>b.textContent.includes(${JSON.stringify(scenario.strings["mini.chip.your_turn"])})).click()`,
  );
async function parcels() {
  const spot = scenario.lang === "ru";
  if (!spot)
    for (const mode of ["launch", "unavailable"]) {
      await launch(mode);
      await shot(mode, ".status p");
    }
  await launch();
  if (width === 320)
    await dom("document.documentElement.style.fontSize='125%'");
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
  if (spot) await wait("q('.ask-weighty')");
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
let scenario;
try {
  const { targetInfos } = await send("Target.getTargets");
  ({ sessionId } = await send("Target.attachToTarget", {
    targetId: targetInfos.find((t) => t.type === "page").targetId,
    flatten: true,
  }));
  await send("Fetch.enable");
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
          await run();
        }
    }
  }
  assert.equal(blocked, 0);
  const paths = new Set(files);
  for (const file of files) {
    assert(paths.has(file.replace("-after-", "-before-")));
    assert(paths.has(file.replace("-before-", "-after-")));
  }
  writeFileSync(`${out}/${suite}.txt`, `${files.sort().join("\n")}\n`);
  console.log(files.length, "PNGs", out);
} finally {
  if (browser.exitCode === null) browser.kill();
  await stopped;
  rmSync(profile, { recursive: true, force: true });
}
