import { describe, expect, it } from "vitest";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { byDay, byWorkflow, median, outcomes, type RunLike } from "./series";

const now = new Date(2026, 11, 11, 15, 0);
const at = (daysAgo: number, hour: number) => timestampFromDate(new Date(2026, 11, 11 - daysAgo, hour, 0));
const run = (workflow: string, status: string, daysAgo: number, minutes = 0, costUsd = 0.1): RunLike => ({
  workflow,
  status,
  costUsd,
  createdAt: at(daysAgo, 9),
  finishedAt: minutes ? timestampFromDate(new Date(2026, 11, 11 - daysAgo, 9, minutes)) : undefined,
});

const runs = [
  run("demo", "succeeded", 0, 10),
  run("demo", "succeeded", 0, 30),
  run("demo", "failed", 1),
  run("fix", "canceled", 2),
  run("fix", "running", 0),
  run("demo", "succeeded", 9, 5), // outside a 7-day window
];

describe("series", () => {
  it("medians", () => {
    expect(median([])).toBeUndefined();
    expect(median([3, 1, 2])).toBe(2);
    expect(median([4, 1, 2, 3])).toBe(2.5);
  });

  it("buckets by day, oldest first, ending today", () => {
    const d = byDay(runs, 7, now);
    expect(d).toHaveLength(7);
    expect(d[6]).toMatchObject({ succeeded: 2, other: 1, leadSeconds: 1200 });
    expect(d[5]).toMatchObject({ failed: 1 });
    expect(d[4]).toMatchObject({ canceled: 1 });
    expect(d.reduce((n, x) => n + x.succeeded + x.failed + x.canceled + x.other, 0)).toBe(5);
    expect(d[0].start).toEqual(new Date(2026, 11, 5));
  });

  it("sums per workflow, busiest first", () => {
    const w = byWorkflow(runs);
    expect(w.map((r) => [r.workflow, r.runs, r.succeeded, r.failed])).toEqual([
      ["demo", 4, 3, 1],
      ["fix", 2, 0, 0],
    ]);
    expect(w[0].leadSeconds).toBe(600);
    expect(w[0].costUsd).toBeCloseTo(0.4);
  });

  it("counts outcomes", () => {
    expect(outcomes(runs)).toEqual({ succeeded: 3, failed: 1, canceled: 1, running: 1 });
  });
});
