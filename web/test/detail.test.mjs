import assert from "node:assert/strict";
import { after, before, describe, test } from "node:test";
import { createServer } from "vite";

const ask = (n, extra = {}) => ({
  card_id: `c${n}`,
  ask: n,
  question: `q${n}`,
  asker: "mgr",
  ...extra,
});
const base = {
  id: "p-1",
  title: "T",
  depot: "dep",
  stage: "decide",
  status: "open",
  state: "wait",
  revision: "abcdef123",
  asks: [],
  stops: [],
  moves: [],
  eta: "12m",
};

describe("parcel detail frame", () => {
  let vite;
  let render;
  let Detail;

  before(async () => {
    globalThis.window ??= {};
    globalThis.window.location ??= { pathname: "/mini", search: "" };
    globalThis.document ??= { hidden: false };
    vite = await createServer({
      root: new URL("..", import.meta.url).pathname,
      logLevel: "silent",
      server: { middlewareMode: true, hmr: false },
    });
    ({ render } = await vite.ssrLoadModule("svelte/server"));
    Detail = (await vite.ssrLoadModule("/src/ParcelDetail.svelte")).default;
  });

  after(async () => {
    await vite?.close();
  });

  const html = (detail) => {
    const noop = () => {};
    return render(Detail, {
      props: {
        detail: { ...base, ...detail },
        tr: (k, v) => (v ? `${k}${JSON.stringify(v)}` : k),
        reduceMotion: true,
        onToggle: noop,
        loadMedia: noop,
        loadScreen: noop,
        interruptSession: noop,
        now: 0,
        lang: "en",
        writeBead: noop,
        addNote: noop,
        toggleHold: noop,
        cancelBead: noop,
        writing: false,
        openAsk: noop,
        openingAsk: false,
        openDetail: noop,
        mediaIndex: undefined,
        mediaCompare: undefined,
      },
    }).body;
  };

  test("head shows stage and ETA; empty regions are not rendered", () => {
    const out = html({});
    assert.match(out, /mini\.eta\{"value":"12m"\}/);
    assert.match(out, /detail-stage[^>]*>decide</);
    assert.doesNotMatch(
      out,
      /timeline-region|evidence-region|class="flow"|mini\.note_btn/,
    );
    assert.match(html({ eta: "", late: "late 5m" }), /late 5m/);
  });

  test("timeline folds routine history behind one collapsed 44px button and keeps ask and current visible", () => {
    const st = (stage, status = "completed", tone = "done") => ({
      stage,
      attempt: 1,
      status,
      tone,
    });
    const out = html({
      asks: [ask(1)],
      stops: [
        st("a"),
        st("b"),
        st("c"),
        st("d"),
        st("e"),
        st("f", "current", "run"),
      ],
    });
    assert.match(out, /class="gap-btn[^"]*"[^>]*aria-expanded="false"/);
    assert.match(out, /mini\.timeline_show\{"n":3\}/);
    assert.doesNotMatch(out, /<strong[^>]*>b<\/strong>/);
    assert.match(out, /<strong[^>]*>f<\/strong>/);
  });

  test("management follows pending warnings, recent defaults lose countdowns and Note stays in chrome", () => {
    const out = html({
      asks: [
        ask(2, {
          default_at: new Date(60000).toISOString(),
          answered_at: new Date(0).toISOString(),
        }),
        ask(1, {
          default_at: new Date(60000).toISOString(),
          weighty: true,
          weight_lines: ["warning"],
        }),
      ],
      moves: [{ kind: "advance", label: "Start", to: "build" }],
    });
    assert.match(
      out,
      /mini.pending_defaults.*q1.*warning.*mini.move_tag.*mini.more_actions.*mini.recent_defaults.*q2.*mini.change_default/s,
    );
    assert.doesNotMatch(
      out.slice(out.indexOf("mini.recent_defaults")),
      /<strong/,
    );
    assert.doesNotMatch(out, /mini.note_btn|mini.hold|mini.cancel_bead/);
    assert.doesNotMatch(html({ status: "closed" }), /mini.more_actions/);
  });

  test("multiple asks are numbered and a lone ask only uses the footer", () => {
    const two = html({ asks: [ask(1), ask(2)] });
    assert.match(two, /mini\.open_ask_num\{"n":1\}/);
    assert.match(two, /mini\.open_ask_num\{"n":2\}/);
    assert.doesNotMatch(html({ asks: [ask(1)] }), /open_ask_num|ask-open-btn/);
  });

  test("a decision reads why, warning, then numbered consequences without answer controls", () => {
    const out = html({
      asks: [
        ask(3, {
          why: "context",
          weighty: true,
          weight_lines: ["warning"],
          options: [
            {
              number: 4,
              label: "skip",
              recommended: true,
              consequence: "retain",
            },
          ],
        }),
      ],
    });
    assert.match(
      out,
      /q3.*context.*warning.*<ol.*>4<.*skip.*mini.ask_recommended.*retain/s,
    );
    assert.doesNotMatch(
      out.slice(out.indexOf("<ol"), out.indexOf("</ol>")),
      /<button|<input|<a /,
    );
  });

  test("timeline and evidence regions mount once when present", () => {
    const out = html({
      stops: [{ stage: "plan", attempt: 1, status: "done" }],
      diff_stat: "1 file",
    });
    assert.equal(out.match(/timeline-region/g).length, 1);
    assert.equal(out.match(/class="[^"]*evidence-region/g).length, 1);
  });

  test("evidence: findings match is not approval; stale, landing fail and missing stay distinct", () => {
    const sha = "abcdef123";
    const out = html({
      head_sha: sha,
      expert_review: { status: "match", verdict: "findings", sha },
      landing_test: { status: "fail", sha },
      gate: { status: "pass", sha, exact_head: false, line: "x" },
    });
    assert.match(out, /expert-pill expert-findings[^>]*>\s*<span[^>]*>!</);
    assert.doesNotMatch(out, /expert-match/);
    assert.match(out, /landing-fail/);
    assert.match(out, /gate-stale/);
    assert.match(out, /<code[^>]*>x<\/code>/);
    assert.match(
      html({ expert_review: { status: "match", verdict: "accepted", sha } }),
      /expert-match.*✓/s,
    );
    assert.match(
      html({ expert_review: { status: "match", sha } }),
      /expert-unknown/,
    );
    assert.match(
      html({ gate: { status: "unknown", sha, exact_head: true } }),
      /gate-unknown/,
    );
    assert.match(
      html({ head_sha: sha, diff_stat: "1 file" }),
      /^(?!.*(expert-pill|landing-pill|gate-pill))/s,
    );
  });

  test("completed stop error stays visible on the rail while notes stay folded", () => {
    const out = html({
      stops: [
        {
          stage: "x",
          attempt: 1,
          status: "completed",
          tone: "fault",
          error: "lock timed out",
          notes: [{ text: "n1" }],
        },
        { stage: "y", attempt: 1, status: "current", tone: "run" },
      ],
    });
    assert.equal(out.match(/lock timed out/g).length, 1);
    assert.doesNotMatch(out, /n1/);
  });
});
