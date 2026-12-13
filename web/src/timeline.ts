import type { Stop } from "./api";

export interface StopRow {
  kind: "stop";
  key: string;
  stop: Stop;
  index: number;
}

export interface GapRow {
  kind: "gap";
  /** Boundary keys of the folded run, stable while the run is unchanged. */
  key: string;
  rows: StopRow[];
}

export type TimelineRow = StopRow | GapRow;

export function stopKey(id: string, stop: Stop): string {
  return `${id}:${stop.stage}:${stop.attempt}${stop.status === "upcoming" ? ":up" : ""}`;
}

// A routine stop finished cleanly. Anything unfamiliar (status, tone, error,
// terminal) stays visible rather than being folded away.
function routine(stop: Stop): boolean {
  return (
    stop.status === "completed" &&
    !stop.terminal &&
    !stop.error &&
    (!stop.tone || stop.tone === "done")
  );
}

/**
 * Plans the rail: pinned stops stay in place, each contiguous run of two or
 * more routine completed stops becomes one gap holding its stops in order.
 */
export function timelineRows(
  stops: readonly Stop[] | null | undefined,
  id = "",
): TimelineRow[] {
  const list = stops ?? [];
  const last = list.length - 1;
  const pinned = list.map((stop, i) => i === 0 || i === last || !routine(stop));
  // Latest completion before the first stop that is not completed (before the
  // final stop on a closed route).
  let edge = list.findIndex((stop) => stop.status !== "completed");
  if (edge < 0) edge = last;
  for (let i = edge - 1; i >= 0; i--) {
    if (list[i].status === "completed") {
      pinned[i] = true;
      break;
    }
  }
  const rows: TimelineRow[] = [];
  let run: StopRow[] = [];
  const flush = () => {
    if (run.length === 1) rows.push(run[0]);
    else if (run.length > 1)
      rows.push({
        kind: "gap",
        key: `gap:${run[0].key}..${run[run.length - 1].key}`,
        rows: run,
      });
    run = [];
  };
  list.forEach((stop, index) => {
    const row: StopRow = { kind: "stop", key: stopKey(id, stop), stop, index };
    if (pinned[index]) {
      flush();
      rows.push(row);
    } else run.push(row);
  });
  flush();
  return rows;
}

export function flattenRows(rows: readonly TimelineRow[]): StopRow[] {
  return rows.flatMap((row) => (row.kind === "gap" ? row.rows : [row]));
}
