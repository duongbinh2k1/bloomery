/** Layered layout of a workflow graph for drawing (left to right). */
export interface GraphInput {
  start: string;
  nodes: { key: string; type: string }[];
  edges: { from: string; to: string; kind: string }[];
}

export interface PlacedNode {
  key: string;
  type: string;
  layer: number;
  row: number;
  x: number;
  y: number;
}

export interface PlacedEdge {
  from: string;
  to: string;
  kind: string;
  /** A back edge points to an earlier or the same layer (a loop). */
  back: boolean;
}

export interface Layout {
  nodes: PlacedNode[];
  edges: PlacedEdge[];
  width: number;
  height: number;
}

export const NODE_W = 172;
export const NODE_H = 58;
const GAP_X = 64;
const GAP_Y = 28;
const PAD = 24;

/**
 * layout places each node in the layer of its longest forward path from
 * start; edges that close a loop (DFS back edges, e.g. reject → goto) do not
 * push layers. Unreachable nodes go to a final layer.
 */
export function layout(g: GraphInput): Layout {
  const out = new Map<string, string[]>();
  for (const n of g.nodes) out.set(n.key, []);
  for (const e of g.edges) out.get(e.from)?.push(e.to);

  // Find back edges with an iterative DFS from start.
  const back = new Set<string>();
  const state = new Map<string, 1 | 2>(); // 1 on stack, 2 done
  const visit = (root: string) => {
    const stack: [string, number][] = [[root, 0]];
    state.set(root, 1);
    while (stack.length) {
      const top = stack[stack.length - 1];
      const next = out.get(top[0]) ?? [];
      if (top[1] >= next.length) {
        state.set(top[0], 2);
        stack.pop();
        continue;
      }
      const to = next[top[1]++];
      const s = state.get(to);
      if (s === 1) back.add(`${top[0]}>${to}`);
      else if (s === undefined && out.has(to)) {
        state.set(to, 1);
        stack.push([to, 0]);
      }
    }
  };
  if (out.has(g.start)) visit(g.start);

  // Longest path over forward edges (Kahn order).
  const layer = new Map<string, number>();
  const indeg = new Map<string, number>();
  for (const n of g.nodes) indeg.set(n.key, 0);
  const fwd = g.edges.filter((e) => !back.has(`${e.from}>${e.to}`) && state.has(e.from) && out.has(e.to));
  for (const e of fwd) indeg.set(e.to, (indeg.get(e.to) ?? 0) + 1);
  const queue = g.nodes.filter((n) => state.has(n.key) && indeg.get(n.key) === 0).map((n) => n.key);
  for (const k of queue) layer.set(k, 0);
  while (queue.length) {
    const k = queue.shift()!;
    for (const e of fwd.filter((f) => f.from === k)) {
      layer.set(e.to, Math.max(layer.get(e.to) ?? 0, (layer.get(k) ?? 0) + 1));
      indeg.set(e.to, (indeg.get(e.to) ?? 1) - 1);
      if (indeg.get(e.to) === 0) queue.push(e.to);
    }
  }
  const maxReached = Math.max(-1, ...layer.values());
  for (const n of g.nodes) if (!layer.has(n.key)) layer.set(n.key, maxReached + 1);

  const rows = new Map<number, number>();
  const nodes: PlacedNode[] = g.nodes
    .slice()
    .sort((a, b) => (layer.get(a.key)! - layer.get(b.key)!) || a.key.localeCompare(b.key))
    .map((n) => {
      const l = layer.get(n.key)!;
      const row = rows.get(l) ?? 0;
      rows.set(l, row + 1);
      return { key: n.key, type: n.type, layer: l, row, x: PAD + l * (NODE_W + GAP_X), y: PAD + row * (NODE_H + GAP_Y) };
    });
  const layers = Math.max(0, ...nodes.map((n) => n.layer)) + 1;
  const maxRows = Math.max(1, ...rows.values());
  const edges = g.edges.map((e) => {
    const a = layer.get(e.from) ?? 0;
    const b = layer.get(e.to) ?? 0;
    return { ...e, back: back.has(`${e.from}>${e.to}`) || b <= a };
  });
  return {
    nodes,
    edges,
    width: PAD * 2 + layers * NODE_W + (layers - 1) * GAP_X,
    height: PAD * 2 + maxRows * NODE_H + (maxRows - 1) * GAP_Y + 72,
  };
}
