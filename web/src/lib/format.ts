import type { Timestamp } from "@bufbuild/protobuf/wkt";

export function toDate(ts?: Timestamp): Date | undefined {
  if (!ts) return undefined;
  return new Date(Number(ts.seconds) * 1000 + Math.floor(ts.nanos / 1e6));
}

export function when(ts?: Timestamp): string {
  const d = toDate(ts);
  return d ? d.toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" }) : "—";
}

export function ago(ts?: Timestamp, now: Date = new Date()): string {
  const d = toDate(ts);
  if (!d) return "—";
  return duration((now.getTime() - d.getTime()) / 1000) + " ago";
}

/** How long until a future time: "in 3h 4m"; "due" once it has passed. */
export function until(ts?: Timestamp, now: Date = new Date()): string {
  const d = toDate(ts);
  if (!d) return "—";
  const s = (d.getTime() - now.getTime()) / 1000;
  return s <= 0 ? "due" : `in ${duration(s)}`;
}

/** Seconds as a compact human duration: 42s, 3m 5s, 2h 4m, 3d 1h. */
export function duration(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds < 0) return "—";
  const s = Math.round(seconds);
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return s % 60 ? `${m}m ${s % 60}s` : `${m}m`;
  const h = Math.floor(m / 60);
  if (h < 24) return m % 60 ? `${h}h ${m % 60}m` : `${h}h`;
  const d = Math.floor(h / 24);
  return h % 24 ? `${d}d ${h % 24}h` : `${d}d`;
}

export function span(start?: Timestamp, end?: Timestamp, now: Date = new Date()): string {
  const a = toDate(start);
  if (!a) return "—";
  const b = toDate(end) ?? now;
  return duration((b.getTime() - a.getTime()) / 1000);
}

export function usd(v: number | undefined): string {
  if (v === undefined) return "—";
  return v < 0.01 && v > 0 ? `$${v.toFixed(4)}` : `$${v.toFixed(2)}`;
}

export function percent(v: number): string {
  return `${Math.round(v * 100)}%`;
}

export function shortId(id: string): string {
  return id.slice(0, 8);
}
