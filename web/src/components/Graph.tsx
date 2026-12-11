import type { NodeInstance, RunGraph } from "@gen/run_pb";
import { useMemo } from "react";
import { layout, NODE_H, NODE_W, type PlacedEdge, type PlacedNode } from "../lib/graph";
import { label, tone, type Tone } from "../lib/status";

const fill: Record<Tone, string> = {
  ok: "var(--ok-wash)",
  bad: "var(--bad-wash)",
  wait: "var(--wait-wash)",
  block: "var(--block-wash)",
  live: "var(--ember-wash)",
  idle: "var(--paper-raised)",
};
const stroke: Record<Tone, string> = {
  ok: "var(--ok)",
  bad: "var(--bad)",
  wait: "var(--wait)",
  block: "var(--block)",
  live: "var(--ember)",
  idle: "var(--rule-strong)",
};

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

export function Graph({ graph, nodes, selected, onSelect }: { graph: RunGraph; nodes: NodeInstance[]; selected?: string; onSelect: (key: string) => void }) {
  const l = useMemo(() => layout(graph), [graph]);
  const latest = useMemo(() => latestByKey(nodes), [nodes]);
  const byKey = new Map(l.nodes.map((n) => [n.key, n]));
  return (
    <div className="graph-wrap">
      <svg width={l.width} height={l.height} role="img" aria-label="Workflow graph">
        <defs>
          <marker id="arrow" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse">
            <path d="M0,0 L10,5 L0,10 z" fill="var(--ink-faint)" />
          </marker>
        </defs>
        {l.edges.map((e, i) => (
          <Edge key={i} e={e} a={byKey.get(e.from)} b={byKey.get(e.to)} lane={l.edges.slice(0, i).filter((x) => x.back).length} />
        ))}
        {l.nodes.map((n) => {
          const info = latest.get(n.key);
          const status = info?.node.status ?? "";
          const t = status ? tone(status) : "idle";
          return (
            <g
              key={n.key}
              className={`graph-node${selected === n.key ? " selected" : ""}`}
              transform={`translate(${n.x},${n.y})`}
              tabIndex={0}
              role="button"
              aria-label={`${n.key}: ${status ? label(status) : "not reached"}`}
              onClick={() => onSelect(n.key)}
              onKeyDown={(ev) => (ev.key === "Enter" || ev.key === " ") && onSelect(n.key)}
            >
              <rect width={NODE_W} height={NODE_H} rx={4} fill={fill[t]} stroke={stroke[t]} strokeWidth={1.5} strokeDasharray={status ? undefined : "4 3"} />
              <text x={10} y={19} fontFamily="var(--font-body)" fontWeight={600} fontSize={13} fill="var(--ink)">
                {n.key.length > 17 ? n.key.slice(0, 16) + "…" : n.key}
              </text>
              <text x={10} y={36} fontFamily="var(--font-mono)" fontSize={10.5} fill="var(--ink-soft)">
                {n.type}
                {status ? ` · ${label(status)}` : ""}
                {info && info.visits > 1 ? ` · v${info.visits}` : ""}
                {info && info.items > 0 ? ` · ${info.items} items` : ""}
              </text>
            </g>
          );
        })}
      </svg>
    </div>
  );
}

/** Edge draws one arrow; back edges get their own lane under the graph. */
function Edge({ e, a, b, lane }: { e: PlacedEdge; a?: PlacedNode; b?: PlacedNode; lane: number }) {
  if (!a || !b) return null;
  const color = e.kind === "reject" || e.kind === "else" ? "var(--bad)" : "var(--ink-faint)";
  let d: string;
  let lx: number;
  let ly: number;
  if (!e.back) {
    const x1 = a.x + NODE_W;
    const y1 = a.y + NODE_H / 2;
    const x2 = b.x - 2;
    const y2 = b.y + NODE_H / 2;
    const mx = (x1 + x2) / 2;
    d = `M${x1},${y1} C${mx},${y1} ${mx},${y2} ${x2},${y2}`;
    lx = mx;
    ly = (y1 + y2) / 2 - 4;
  } else {
    // Loops arc under the graph back to their target.
    const x1 = a.x + NODE_W / 2;
    const y1 = a.y + NODE_H;
    const x2 = b.x + NODE_W / 2;
    const y2 = b.y + NODE_H + 2;
    const depth = Math.max(y1, y2) + 24 + (lane % 4) * 12;
    d = `M${x1},${y1} C${x1},${depth} ${x2},${depth} ${x2},${y2}`;
    lx = (x1 + x2) / 2;
    ly = depth - 6;
  }
  return (
    <g>
      <path d={d} fill="none" stroke={color} strokeWidth={1.3} strokeDasharray={e.back ? "5 4" : undefined} markerEnd="url(#arrow)" />
      {e.kind !== "next" && (
        <text x={lx} y={ly} textAnchor="middle" fontFamily="var(--font-mono)" fontSize={10} fill={color}>
          {e.kind}
        </text>
      )}
    </g>
  );
}
