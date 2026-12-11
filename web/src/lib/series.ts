/** Client-side summaries of a list of runs, for the Metrics charts. */
import type { Timestamp } from "@bufbuild/protobuf/wkt";
import { toDate } from "./format";

export interface RunLike {
  workflow: string;
  status: string;
  costUsd: number;
  createdAt?: Timestamp;
  finishedAt?: Timestamp;
}

export interface Day {
  /** Local midnight that starts the day. */
  start: Date;
  succeeded: number;
  failed: number;
  canceled: number;
  other: number;
  /** Median seconds from creation to success of the day's succeeded runs. */
  leadSeconds?: number;
}

export interface WorkflowRow {
  workflow: string;
  runs: number;
  succeeded: number;
  failed: number;
  leadSeconds?: number;
  costUsd: number;
}

const DAY_MS = 86_400_000;

export function median(xs: number[]): number | undefined {
  if (xs.length === 0) return undefined;
  const s = [...xs].sort((a, b) => a - b);
  const m = Math.floor(s.length / 2);
  return s.length % 2 ? s[m] : (s[m - 1] + s[m]) / 2;
}

function lead(r: RunLike): number | undefined {
  const a = toDate(r.createdAt);
  const b = toDate(r.finishedAt);
  return r.status === "succeeded" && a && b ? (b.getTime() - a.getTime()) / 1000 : undefined;
}

function midnight(d: Date): Date {
  return new Date(d.getFullYear(), d.getMonth(), d.getDate());
}

/** byDay buckets runs by the local day they were created, oldest first, ending today. */
export function byDay(runs: RunLike[], days: number, now: Date = new Date()): Day[] {
  const today = midnight(now);
  const out: Day[] = Array.from({ length: days }, (_, i) => ({
    start: new Date(today.getFullYear(), today.getMonth(), today.getDate() - (days - 1 - i)),
    succeeded: 0,
    failed: 0,
    canceled: 0,
    other: 0,
  }));
  const leads: number[][] = out.map(() => []);
  for (const r of runs) {
    const c = toDate(r.createdAt);
    if (!c) continue;
    const i = days - 1 - Math.round((today.getTime() - midnight(c).getTime()) / DAY_MS);
    if (i < 0 || i >= days) continue;
    const d = out[i];
    if (r.status === "succeeded") d.succeeded++;
    else if (r.status === "failed") d.failed++;
    else if (r.status === "canceled") d.canceled++;
    else d.other++;
    const l = lead(r);
    if (l !== undefined) leads[i].push(l);
  }
  return out.map((d, i) => ({ ...d, leadSeconds: median(leads[i]) }));
}

/** byWorkflow sums runs per workflow, busiest first. */
export function byWorkflow(runs: RunLike[]): WorkflowRow[] {
  const m = new Map<string, { row: WorkflowRow; leads: number[] }>();
  for (const r of runs) {
    let e = m.get(r.workflow);
    if (!e) {
      e = { row: { workflow: r.workflow, runs: 0, succeeded: 0, failed: 0, costUsd: 0 }, leads: [] };
      m.set(r.workflow, e);
    }
    e.row.runs++;
    if (r.status === "succeeded") e.row.succeeded++;
    if (r.status === "failed") e.row.failed++;
    e.row.costUsd += r.costUsd;
    const l = lead(r);
    if (l !== undefined) e.leads.push(l);
  }
  return [...m.values()]
    .map(({ row, leads }) => ({ ...row, leadSeconds: median(leads) }))
    .sort((a, b) => b.runs - a.runs || a.workflow.localeCompare(b.workflow));
}

/** outcomes counts runs by final status; anything not finished is "running". */
export function outcomes(runs: RunLike[]): { succeeded: number; failed: number; canceled: number; running: number } {
  const o = { succeeded: 0, failed: 0, canceled: 0, running: 0 };
  for (const r of runs) {
    if (r.status === "succeeded" || r.status === "failed" || r.status === "canceled") o[r.status]++;
    else o.running++;
  }
  return o;
}
