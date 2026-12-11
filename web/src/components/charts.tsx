import { useId, useState } from "react";
import { duration } from "../lib/format";
import type { Day } from "../lib/series";

const W = 720;
const H = 220;
const TOP = 12;
const BASE = 196;

const SERIES = [
  { key: "succeeded", label: "Succeeded", grad: ["#5bf0a8", "#1e8a58"] },
  { key: "failed", label: "Failed", grad: ["#ff8080", "#c73a3a"] },
  { key: "canceled", label: "Canceled", grad: ["#8f80d6", "#5b4d9e"] },
  { key: "other", label: "Running", grad: ["#ffae6b", "#e0640c"] },
] as const;

/** RunsChart stacks runs per day and draws the median lead time over them. */
export function RunsChart({ days }: { days: Day[] }) {
  const id = useId().replace(/:/g, "");
  const [hover, setHover] = useState<number>(days.length - 1);
  const total = (d: Day) => d.succeeded + d.failed + d.canceled + d.other;
  const maxRuns = Math.max(4, ...days.map(total));
  const top = Math.ceil(maxRuns / 4) * 4;
  const maxLead = Math.max(60, ...days.map((d) => d.leadSeconds ?? 0));
  const slot = W / days.length;
  const bw = Math.max(4, Math.min(44, slot * 0.56));
  const y = (v: number) => BASE - (v / top) * (BASE - TOP);
  const ly = (s: number) => BASE - (s / maxLead) * (BASE - TOP - 8);
  const pts = days.map((d, i) => (d.leadSeconds !== undefined ? [i * slot + slot / 2, ly(d.leadSeconds)] : null)).filter((p): p is number[] => p !== null);
  const line = pts.map((p) => p.join(",")).join(" ");
  const area = pts.length > 1 ? `M${pts[0][0]},${BASE} L${pts.map((p) => p.join(",")).join(" L")} L${pts[pts.length - 1][0]},${BASE} Z` : "";
  const h = days[hover];
  const every = Math.ceil(days.length / 8);

  return (
    <div className="chart">
      <ul className="legend">
        {SERIES.slice(0, 3).map((s) => (
          <li key={s.key}>
            <span className="swatch" style={{ background: s.grad[0] }} /> {s.label}
          </li>
        ))}
        <li>
          <span className="swatch line" /> Lead time p50
        </li>
      </ul>
      <div className="chart-body">
        <svg viewBox={`0 0 ${W} ${H}`} preserveAspectRatio="none" role="img" aria-label={`Runs per day over ${days.length} days with median lead time`}>
          <defs>
            {SERIES.map((s) => (
              <linearGradient key={s.key} id={`${id}-${s.key}`} x1="0" y1="0" x2="0" y2="1">
                <stop offset="0" stopColor={s.grad[0]} />
                <stop offset="1" stopColor={s.grad[1]} />
              </linearGradient>
            ))}
            <linearGradient id={`${id}-area`} x1="0" y1="0" x2="0" y2="1">
              <stop offset="0" stopColor="#ff7a1a" stopOpacity=".28" />
              <stop offset="1" stopColor="#ff7a1a" stopOpacity="0" />
            </linearGradient>
          </defs>
          {[1, 2, 3].map((g) => (
            <line key={g} x1={0} x2={W} y1={y((top / 4) * g)} y2={y((top / 4) * g)} className="grid" />
          ))}
          <line x1={0} x2={W} y1={BASE} y2={BASE} className="axis" />
          <rect x={hover * slot + 2} y={0} width={slot - 4} height={BASE} rx={8} className="hover-band" />
          {days.map((d, i) => {
            let acc = 0;
            return (
              <g key={i} className="bar" style={{ animationDelay: `${i * 30}ms` }}>
                {SERIES.map((s) => {
                  const v = d[s.key];
                  if (!v) return null;
                  const y1 = y(acc + v);
                  const y0 = y(acc);
                  acc += v;
                  return <rect key={s.key} x={i * slot + (slot - bw) / 2} y={y1 + 1} width={bw} height={Math.max(1, y0 - y1 - 2)} rx={Math.min(4, bw / 4)} fill={`url(#${id}-${s.key})`} />;
                })}
                <rect x={i * slot} y={0} width={slot} height={BASE} fill="transparent" onMouseEnter={() => setHover(i)} />
              </g>
            );
          })}
          {area && <path d={area} fill={`url(#${id}-area)`} pointerEvents="none" />}
          {pts.length > 1 && <polyline points={line} className="lead" pathLength={1} vectorEffect="non-scaling-stroke" pointerEvents="none" />}
        </svg>
        <span className="y-max mono">{top}</span>
        {h && (
          <div className="tip" style={{ left: `${Math.min(78, Math.max(0, ((hover + 0.5) / days.length) * 100 - 10))}%` }}>
            <b>{h.start.toLocaleDateString(undefined, { weekday: "short", month: "short", day: "numeric" })}</b>
            <span>
              Succeeded <em className="ok">{h.succeeded}</em>
            </span>
            <span>
              Failed <em className="bad">{h.failed}</em>
            </span>
            {h.canceled > 0 && (
              <span>
                Canceled <em>{h.canceled}</em>
              </span>
            )}
            {h.other > 0 && (
              <span>
                Running <em>{h.other}</em>
              </span>
            )}
            <span>
              Lead time p50 <em className="lead-t">{h.leadSeconds !== undefined ? duration(h.leadSeconds) : "—"}</em>
            </span>
          </div>
        )}
      </div>
      <div className="x-axis mono" aria-hidden="true">
        {days.map((d, i) => (
          <span key={i}>{i === days.length - 1 ? "Today" : i % every === 0 ? d.start.toLocaleDateString(undefined, { month: "short", day: "numeric" }) : ""}</span>
        ))}
      </div>
    </div>
  );
}

export interface Slice {
  label: string;
  value: number;
  color: string;
}

/** Donut shows shares of a whole with a figure in the middle. */
export function Donut({ slices, center, caption }: { slices: Slice[]; center: string; caption: string }) {
  const r = 54;
  const c = 2 * Math.PI * r;
  const sum = slices.reduce((n, s) => n + s.value, 0);
  let off = 0;
  return (
    <div className="donut">
      <div className="donut-ring">
        <svg width={140} height={140} viewBox="0 0 140 140" role="img" aria-label={slices.map((s) => `${s.label} ${s.value}`).join(", ")}>
          <circle cx={70} cy={70} r={r} className="donut-track" />
          {sum > 0 &&
            slices
              .filter((s) => s.value > 0)
              .map((s) => {
                const len = (s.value / sum) * c;
                const gap = slices.filter((x) => x.value > 0).length > 1 ? 3 : 0;
                const el = (
                  <circle
                    key={s.label}
                    cx={70}
                    cy={70}
                    r={r}
                    fill="none"
                    stroke={s.color}
                    strokeWidth={14}
                    strokeDasharray={`${Math.max(0, len - gap)} ${c - len + gap}`}
                    strokeDashoffset={-off}
                    transform="rotate(-90 70 70)"
                    className="donut-seg"
                  />
                );
                off += len;
                return el;
              })}
        </svg>
        <span className="donut-center">
          <span className="mono">{center}</span>
          <small>{caption}</small>
        </span>
      </div>
      <ul className="donut-legend">
        {slices.map((s) => (
          <li key={s.label}>
            <span className="swatch" style={{ background: s.color }} />
            <span>{s.label}</span>
            <span className="mono">{sum ? Math.round((s.value / sum) * 100) : 0}%</span>
          </li>
        ))}
      </ul>
    </div>
  );
}
