const TABS = ["nodes", "tasks", "artifacts", "evidence", "signal"] as const;

/** A tab of the run page. */
export type RunTab = (typeof TABS)[number];

/**
 * The run page tab named in the URL (`?tab=evidence`: the SCM's evidence
 * status links there, ADR 0060); the graph for none or an unknown name.
 */
export function tabOf(v: string | null): RunTab {
  return TABS.find((t) => t === v) ?? "nodes";
}
