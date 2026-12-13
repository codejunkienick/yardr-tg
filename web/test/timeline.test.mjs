import assert from "node:assert/strict";
import { describe, test } from "node:test";
import { flattenRows, timelineRows } from "../src/timeline.ts";

const done = (stage, attempt = 1, extra = {}) => ({
  stage,
  attempt,
  status: "completed",
  tone: "done",
  ...extra,
});
const cur = (stage, extra = {}) => ({
  stage,
  attempt: 1,
  status: "current",
  tone: "run",
  ...extra,
});
const up = (stage, extra = {}) => ({
  stage,
  attempt: 1,
  status: "upcoming",
  tone: "upcoming",
  ...extra,
});
const shape = (rows) =>
  rows.map((r) =>
    r.kind === "gap"
      ? `[${r.rows.map((x) => x.stop.stage).join(",")}]`
      : r.stop.stage,
  );

describe("timelineRows", () => {
  test("short and empty routes never fold", () => {
    assert.deepEqual(timelineRows(null), []);
    assert.deepEqual(timelineRows([]), []);
    assert.deepEqual(shape(timelineRows([done("a"), done("b"), cur("c")])), [
      "a",
      "b",
      "c",
    ]);
  });

  test("open route folds the middle and pins first, milestone, current, upcoming", () => {
    const stops = [
      done("a"),
      done("b"),
      done("c"),
      done("d"),
      done("e"),
      cur("f"),
      up("g"),
      up("h", { terminal: true }),
    ];
    const rows = timelineRows(stops, "p1");
    assert.deepEqual(shape(rows), ["a", "[b,c,d]", "e", "f", "g", "h"]);
    assert.equal(rows[1].key, "gap:p1:b:1..p1:d:1");
    assert.equal(rows[3].key, "p1:f:1");
    assert.equal(rows[4].key, "p1:g:1:up");
  });

  test("closed route without current keeps the final and the completion before it", () => {
    const stops = [
      done("a"),
      done("b"),
      done("c"),
      done("d"),
      done("e"),
      done("f", 1, { terminal: true, outcome: "merged" }),
    ];
    assert.deepEqual(shape(timelineRows(stops)), ["a", "[b,c,d]", "e", "f"]);
  });

  test("repeated repair attempts stay intact inside a gap", () => {
    const stops = [
      done("new"),
      done("review"),
      done("repair", 1),
      done("review", 2),
      done("repair", 2),
      done("review", 3),
      cur("approved"),
    ];
    const rows = timelineRows(stops, "p");
    assert.deepEqual(shape(rows), [
      "new",
      "[review,repair,review,repair]",
      "review",
      "approved",
    ]);
    assert.deepEqual(
      rows[1].rows.map((r) => r.key),
      ["p:review:1", "p:repair:1", "p:review:2", "p:repair:2"],
    );
  });

  test("fault, wait and error stops separate runs and stay visible", () => {
    const stops = [
      done("a"),
      done("b"),
      done("c"),
      done("d", 1, { tone: "fault" }),
      done("e"),
      done("f"),
      done("g", 1, { error: "boom" }),
      done("h"),
      done("i"),
      done("j"),
      cur("k"),
    ];
    assert.deepEqual(shape(timelineRows(stops)), [
      "a",
      "[b,c]",
      "d",
      "[e,f]",
      "g",
      "[h,i]",
      "j",
      "k",
    ]);
  });

  test("unknown states and absent fields are preserved, not folded", () => {
    const stops = [
      done("a"),
      { stage: "b", attempt: 1, status: "paused" },
      done("c", 1, { tone: "weird" }),
      { stage: "d", attempt: 1, status: "completed" },
      { stage: "e", attempt: 1, status: "completed" },
      cur("f"),
    ];
    assert.deepEqual(shape(timelineRows(stops)), ["a", "b", "c", "[d,e]", "f"]);
  });

  test("moving current keeps keys of unchanged stops and drops stale gaps", () => {
    const base = [
      done("a"),
      done("b"),
      done("c"),
      done("d"),
      cur("e"),
      up("f"),
    ];
    const before = timelineRows(base, "p");
    const after = timelineRows([...base.slice(0, 4), done("e"), cur("f")], "p");
    assert.equal(before[1].key, "gap:p:b:1..p:c:1");
    assert.notEqual(after.find((r) => r.kind === "gap")?.key, before[1].key);
    assert.equal(before.at(-2).key, "p:e:1");
    assert.equal(before.at(-1).key, "p:f:1:up");
  });

  test("flattening reproduces every stop in order", () => {
    for (const stops of [
      [],
      [done("a")],
      [done("a"), done("b"), done("c"), done("d"), cur("e"), up("f")],
      [
        done("a"),
        done("b", 1, { error: "x" }),
        done("c"),
        done("d"),
        done("e", 1, { terminal: true }),
      ],
    ]) {
      assert.deepEqual(
        flattenRows(timelineRows(stops)).map((r) => r.stop),
        stops,
      );
    }
  });
});
