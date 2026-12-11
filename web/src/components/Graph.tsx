import type { NodeInstance, RunGraph } from "@gen/run_pb";
import { useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent, type PointerEvent } from "react";
import { layout, NODE_H, NODE_W, type Layout, type PlacedEdge, type PlacedNode } from "../lib/graph";
import { label, tone } from "../lib/status";
import { centerOn, fit, start, visible, zoomAt, type View } from "../lib/viewport";
import { FitIcon, MinusIcon, PlusIcon } from "./icons";

/** The latest top-level activation of each node key, and its visit count. */
export function latestByKey(nodes: NodeInstance[]): Map<string, { node: NodeInstance; visits: number; items: number }> {
  const out = new Map<string, { node: NodeInstance; visits: number; items: number }>();
  for (const n of nodes) {
    if (n.parentId) continue;
    const cur = out.get(n.key);
    if (!cur || n.visit > cur.node.visit) out.set(n.key, { node: n, visits: n.visit, items: 0 });
  }
  for (const n of nodes) {
    if (!n.parentId) continue;
    const parent = nodes.find((p) => p.id === n.parentId);
    const cur = parent && out.get(parent.key);
    if (cur && cur.node.id === parent.id) cur.items++;
  }
  return out;
}

const STEP = 1.2;
/** Arrow heads per edge class; SVG markers cannot take the path's color everywhere. */
const ARROWS: Record<string, string> = { plain: "var(--border-hover-2)", live: "var(--ember)", done: "var(--ok-line)", alt: "var(--bad-text)" };
const MINI_W = 180;
const MINI_H = 64;

interface Props {
  graph: RunGraph;
  nodes: NodeInstance[];
  selected?: string;
  onSelect: (key: string) => void;
}

/** Graph draws the run's workflow on a canvas you can pan, zoom and follow. */
export function Graph({ graph, nodes, selected, onSelect }: Props) {
  const l = useMemo(() => layout(graph), [graph]);
  const latest = useMemo(() => latestByKey(nodes), [nodes]);
  const box = useRef<HTMLDivElement>(null);
  const [size, setSize] = useState({ w: 0, h: 0 });
  const [view, setView] = useState<View>({ x: 0, y: 0, k: 1 });
  const [follow, setFollow] = useState(true);
  const fitted = useRef(false);
  const drag = useRef<{ x: number; y: number; vx: number; vy: number } | null>(null);
  const [dragging, setDragging] = useState(false);

  useEffect(() => {
    const el = box.current;
    if (!el) return;
    const ro = new ResizeObserver(([e]) => setSize({ w: e.contentRect.width, h: e.contentRect.height }));
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  const doFit = useCallback(() => setView(fit(l.width, l.height, size.w, size.h)), [l, size]);
  useEffect(() => {
    if (!fitted.current && size.w > 0) {
      fitted.current = true;
      setView(start(l.width, l.height, size.w, size.h));
    }
  }, [size, l]);

  // Follow: keep the first running node in view as the run moves on.
  const liveKey = l.nodes.find((n) => tone(latest.get(n.key)?.node.status ?? "") === "live")?.key;
  useEffect(() => {
    if (!follow || !liveKey || size.w === 0) return;
    const n = l.nodes.find((p) => p.key === liveKey);
    if (!n) return;
    setView((v) => {
      const vis = visible(v, size.w, size.h);
      const inside = n.x >= vis.x && n.x + NODE_W <= vis.x + vis.w && n.y >= vis.y && n.y + NODE_H <= vis.y + vis.h;
      return inside ? v : centerOn(v, n.x + NODE_W / 2, n.y + NODE_H / 2, size.w, size.h);
    });
  }, [follow, liveKey, l, size]);

  // ⌘/Ctrl + wheel (and trackpad pinch) zooms; a plain wheel scrolls the page.
  useEffect(() => {
    const el = box.current;
    if (!el) return;
    const onWheel = (e: WheelEvent) => {
      if (!e.ctrlKey && !e.metaKey) return;
      e.preventDefault();
      const r = el.getBoundingClientRect();
      setView((v) => zoomAt(v, Math.exp(-e.deltaY * 0.002), e.clientX - r.left, e.clientY - r.top));
    };
    el.addEventListener("wheel", onWheel, { passive: false });
    return () => el.removeEventListener("wheel", onWheel);
  }, []);

  const zoomBy = (f: number) => setView((v) => zoomAt(v, f, size.w / 2, size.h / 2));
  const onKeyDown = (e: KeyboardEvent) => {
    if (e.target !== box.current) return;
    if (e.key === "+" || e.key === "=") zoomBy(STEP);
    else if (e.key === "-") zoomBy(1 / STEP);
    else if (e.key === "0") doFit();
    else return;
    e.preventDefault();
  };
  const onPointerDown = (e: PointerEvent) => {
    if (e.button !== 0 || (e.target as Element).closest(".gn, .graph-tools, .minimap")) return;
    drag.current = { x: e.clientX, y: e.clientY, vx: view.x, vy: view.y };
    (e.currentTarget as HTMLElement).setPointerCapture(e.pointerId);
    setDragging(true);
    setFollow(false);
  };
  const onPointerMove = (e: PointerEvent) => {
    const d = drag.current;
    if (d) setView((v) => ({ ...v, x: d.vx + e.clientX - d.x, y: d.vy + e.clientY - d.y }));
  };
  const endDrag = () => {
    drag.current = null;
    setDragging(false);
  };

  const byKey = new Map(l.nodes.map((n) => [n.key, n]));
  const toneOf = (key: string) => tone(latest.get(key)?.node.status ?? "");
  const statusOf = (key: string) => latest.get(key)?.node.status ?? "";

  return (
    <div
      ref={box}
      className={`graph-canvas${dragging ? " dragging" : ""}`}
      tabIndex={0}
      aria-label="Workflow graph. Drag to pan, plus and minus to zoom, 0 to fit."
      onKeyDown={onKeyDown}
      onPointerDown={onPointerDown}
      onPointerMove={onPointerMove}
      onPointerUp={endDrag}
      onPointerCancel={endDrag}
    >
      <svg width="100%" height="100%" role="group" aria-label="Workflow nodes">
        <defs>
          {Object.entries(ARROWS).map(([id, color]) => (
            <marker key={id} id={`arrow-${id}`} viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse">
              <path d="M0,0 L10,5 L0,10 z" style={{ fill: color }} />
            </marker>
          ))}
        </defs>
        <g transform={`translate(${view.x},${view.y}) scale(${view.k})`}>
          {l.edges.map((e, i) => (
            <Edge key={i} e={e} a={byKey.get(e.from)} b={byKey.get(e.to)} lane={l.edges.slice(0, i).filter((x) => x.back).length} from={toneOf(e.from)} to={toneOf(e.to)} reached={!!statusOf(e.to)} />
          ))}
          {l.nodes.map((n) => (
            <Node key={n.key} n={n} info={latest.get(n.key)} selected={selected === n.key} onSelect={onSelect} />
          ))}
        </g>
      </svg>

      <div className="graph-tools" role="toolbar" aria-label="Graph view">
        <button className="gbtn" onClick={() => zoomBy(1 / STEP)} aria-label="Zoom out">
          <MinusIcon size={14} />
        </button>
        <span className="mono zoom">{Math.round(view.k * 100)}%</span>
        <button className="gbtn" onClick={() => zoomBy(STEP)} aria-label="Zoom in">
          <PlusIcon size={14} />
        </button>
        <span className="sep" aria-hidden="true" />
        <button className="gbtn" onClick={doFit} aria-label="Fit to screen">
          <FitIcon size={14} />
        </button>
        <button className="gbtn wide" aria-pressed={follow} onClick={() => setFollow((f) => !f)}>
          Follow running
        </button>
      </div>
      <span className="graph-hint">Drag to pan · ⌘ + scroll to zoom · click a node</span>
      <Minimap l={l} view={view} size={size} toneOf={toneOf} onJump={(x, y) => setView((v) => centerOn(v, x, y, size.w, size.h))} />
    </div>
  );
}

function Node({ n, info, selected, onSelect }: { n: PlacedNode; info?: { node: NodeInstance; visits: number; items: number }; selected: boolean; onSelect: (key: string) => void }) {
  const status = info?.node.status ?? "";
  const t = status ? tone(status) : "idle";
  const sub = [n.type, status ? label(status) : "not reached", info && info.visits > 1 ? `v${info.visits}` : "", info && info.items > 0 ? `${info.items} items` : ""].filter(Boolean).join(" · ");
  return (
    <g
      className={`gn ${t}${status ? "" : " unreached"}${selected ? " selected" : ""}`}
      transform={`translate(${n.x},${n.y})`}
      style={{ animationDelay: `${n.layer * 60}ms` }}
      tabIndex={0}
      role="button"
      aria-pressed={selected}
      aria-label={`${n.key}: ${status ? label(status) : "not reached"}`}
      onClick={() => onSelect(n.key)}
      onKeyDown={(ev) => {
        if (ev.key === "Enter" || ev.key === " ") {
          ev.preventDefault();
          onSelect(n.key);
        }
      }}
    >
      {t === "live" && <rect className="glow" width={NODE_W} height={NODE_H} rx={12} />}
      <rect className="box" width={NODE_W} height={NODE_H} rx={12} />
      <text x={14} y={24} className="title">
        {n.key.length > 19 ? n.key.slice(0, 18) + "…" : n.key}
      </text>
      <text x={14} y={42} className="sub">
        {sub.length > 23 ? sub.slice(0, 22) + "…" : sub}
      </text>
      {t === "live" && (
        <g className="progress" transform={`translate(14,${NODE_H - 7})`}>
          <rect width={NODE_W - 28} height={2} rx={1} className="track" />
          <rect width={(NODE_W - 28) * 0.35} height={2} rx={1} className="bar" />
        </g>
      )}
    </g>
  );
}

/** Edge draws one arrow; back edges get their own lane under the graph. */
function Edge({ e, a, b, lane, from, to, reached }: { e: PlacedEdge; a?: PlacedNode; b?: PlacedNode; lane: number; from: string; to: string; reached: boolean }) {
  if (!a || !b) return null;
  let d: string;
  let lx: number;
  let ly: number;
  if (!e.back) {
    const x1 = a.x + NODE_W;
    const y1 = a.y + NODE_H / 2;
    const x2 = b.x - 3;
    const y2 = b.y + NODE_H / 2;
    const mx = (x1 + x2) / 2;
    d = `M${x1},${y1} C${mx},${y1} ${mx},${y2} ${x2},${y2}`;
    lx = mx;
    ly = (y1 + y2) / 2 - 6;
  } else {
    // Loops arc under the graph back to their target.
    const x1 = a.x + NODE_W / 2;
    const y1 = a.y + NODE_H;
    const x2 = b.x + NODE_W / 2;
    const y2 = b.y + NODE_H + 3;
    const depth = Math.max(y1, y2) + 26 + (lane % 4) * 12;
    d = `M${x1},${y1} C${x1},${depth} ${x2},${depth} ${x2},${y2}`;
    lx = (x1 + x2) / 2;
    ly = depth - 6;
  }
  const cls = e.kind === "reject" || e.kind === "else" ? "alt" : to === "live" && !e.back ? "live" : from === "ok" && reached ? "done" : "";
  return (
    <g className={`ge ${cls}${e.back ? " back" : ""}`}>
      <path d={d} markerEnd={`url(#arrow-${cls || "plain"})`} />
      {e.kind !== "next" && (
        <text x={lx} y={ly} textAnchor="middle">
          {e.kind}
        </text>
      )}
    </g>
  );
}

function Minimap({ l, view, size, toneOf, onJump }: { l: Layout; view: View; size: { w: number; h: number }; toneOf: (k: string) => string; onJump: (x: number, y: number) => void }) {
  if (size.w === 0 || l.width === 0) return null;
  const s = Math.min(MINI_W / l.width, MINI_H / l.height);
  const vis = visible(view, size.w, size.h);
  // The viewport box, clipped to the minimap.
  const x0 = Math.max(0, vis.x * s);
  const y0 = Math.max(0, vis.y * s);
  const x1 = Math.min(MINI_W, (vis.x + vis.w) * s);
  const y1 = Math.min(MINI_H, (vis.y + vis.h) * s);
  return (
    <svg
      className="minimap"
      width={MINI_W}
      height={MINI_H}
      aria-hidden="true"
      onClick={(e) => {
        const r = e.currentTarget.getBoundingClientRect();
        onJump((e.clientX - r.left) / s, (e.clientY - r.top) / s);
      }}
    >
      {l.nodes.map((n) => (
        <rect key={n.key} className={`mm ${toneOf(n.key)}`} x={n.x * s} y={n.y * s} width={NODE_W * s} height={NODE_H * s} rx={2} />
      ))}
      <rect className="mm-view" x={x0} y={y0} width={Math.max(0, x1 - x0)} height={Math.max(0, y1 - y0)} rx={3} />
    </svg>
  );
}
