/** Reading a Workflow resource's spec for the Start run dialog. */
type Obj = { [key: string]: unknown };

export interface PlanStep {
  key: string;
  type: string;
  /** A short phrase of what the node does, or "" when nothing useful is known. */
  detail: string;
}

const isObj = (v: unknown): v is Obj => typeof v === "object" && v !== null && !Array.isArray(v);
const str = (v: unknown): string => (typeof v === "string" ? v : "");

function detail(node: Obj): string {
  switch (node.type) {
    case "agent":
      return str(node.agent) ? `agent ${str(node.agent)}` : "";
    case "human": {
      const a = isObj(node.approvers) ? node.approvers : {};
      const n = typeof a.count === "number" ? a.count : 1;
      const role = str(a.role);
      return `${n} approval${n === 1 ? "" : "s"}${role ? ` by ${role}` : ""}`;
    }
    case "foreach":
      return typeof node.maxParallel === "number" ? `one task per item, ${node.maxParallel} at once` : "one task per item";
    case "script":
      return str(node.run);
    case "wait":
      return str(node.signal) ? `waits for ${str(node.signal)}` : "waits for a signal";
    case "action":
      return str(node.action);
    case "gate":
      return "checks a condition";
    case "subflow":
      return str(node.workflow) ? `runs workflow ${str(node.workflow)}` : "";
    default:
      return "";
  }
}

/**
 * plan lists the nodes of a workflow spec in the order a run meets them on
 * its happy path (start, then next/then), followed by any nodes not reached.
 */
export function plan(spec: Obj | undefined): PlanStep[] {
  const nodes = spec && isObj(spec.nodes) ? spec.nodes : {};
  const seen = new Set<string>();
  const out: PlanStep[] = [];
  const add = (key: string) => {
    const n = nodes[key];
    if (seen.has(key) || !isObj(n)) return false;
    seen.add(key);
    out.push({ key, type: str(n.type), detail: detail(n) });
    return true;
  };
  let cur = spec ? str(spec.start) : "";
  while (cur && add(cur)) {
    const n = nodes[cur] as Obj;
    cur = str(n.next) || str(n.then);
  }
  for (const key of Object.keys(nodes)) add(key);
  return out;
}

/** approvals counts the people a run of this spec needs on its happy path. */
export function approvals(steps: PlanStep[], spec: Obj | undefined): number {
  const nodes = spec && isObj(spec.nodes) ? spec.nodes : {};
  return steps.filter((s) => s.type === "human").reduce((sum, s) => {
    const a = isObj(nodes[s.key]) && isObj((nodes[s.key] as Obj).approvers) ? ((nodes[s.key] as Obj).approvers as Obj) : {};
    return sum + (typeof a.count === "number" ? a.count : 1);
  }, 0);
}

/**
 * inputsSchema turns a workflow's `inputs` map ({name: {type, required, …}})
 * into the flat JSON Schema object that SchemaForm renders.
 */
export function inputsSchema(spec: Obj | undefined): Obj {
  const inputs = spec && isObj(spec.inputs) ? spec.inputs : {};
  const properties: Obj = {};
  const required: string[] = [];
  for (const [name, raw] of Object.entries(inputs)) {
    const def = isObj(raw) ? raw : {};
    const { required: req, ...rest } = def;
    properties[name] = rest;
    if (req === true) required.push(name);
  }
  return { type: "object", properties, required };
}
