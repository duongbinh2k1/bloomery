import { useQuery } from "@tanstack/react-query";
import { useSearchParams } from "react-router-dom";
import { stringify } from "yaml";
import { api } from "../api";
import { Empty, ErrorNote, PageHead } from "../components/ui";
import { when } from "../lib/format";

const KINDS = ["Organization", "Unit", "Project", "Pack", "Workflow", "Policy", "AgentProfile", "SandboxTemplate", "DataPlan", "Skill"];

/** A read-only view of applied resources; changes go through `bloomery apply`. */
export function ResourcesPage() {
  const [params, setParams] = useSearchParams();
  const kind = params.get("kind") ?? "Workflow";
  const picked = params.get("name") ?? "";
  const list = useQuery({ queryKey: ["resources", kind], queryFn: () => api.resources.list({ kind, pageSize: 500 }) });
  const rows = list.data?.resources ?? [];
  const current = rows.find((r) => `${r.metadata?.scope}/${r.metadata?.name}` === picked);
  const set = (k: Record<string, string>) => setParams(new URLSearchParams({ kind, ...k }), { replace: true });
  return (
    <>
      <PageHead eyebrow="Configuration (read-only)" title="Resources" />
      <div className="row" style={{ marginBottom: "var(--space-4)" }}>
        <label className="field">
          Kind
          <select value={kind} onChange={(e) => setParams(new URLSearchParams({ kind: e.target.value }), { replace: true })}>
            {KINDS.map((k) => (
              <option key={k}>{k}</option>
            ))}
          </select>
        </label>
      </div>
      <ErrorNote error={list.error} />
      {list.isSuccess && rows.length === 0 ? (
        <Empty>No {kind} resources.</Empty>
      ) : (
        <div className="run-head" style={{ gridTemplateColumns: "minmax(14rem, 22rem) 1fr" }}>
          <table className="ledger">
            <thead>
              <tr>
                <th>Name</th>
                <th>Scope</th>
                <th className="num">Gen</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => {
                const id = `${r.metadata?.scope}/${r.metadata?.name}`;
                return (
                  <tr key={id} className={`link${id === picked ? " selected" : ""}`} onClick={() => set({ name: id })}>
                    <td>{r.metadata?.name}</td>
                    <td className="mono">{r.metadata?.scope}</td>
                    <td className="num">{r.status?.generation.toString()}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
          {current ? (
            <div className="stack">
              <p className="note">Updated {when(current.status?.updateTime)}</p>
              <pre className="doc">
                {stringify({ apiVersion: current.apiVersion, kind: current.kind, metadata: { name: current.metadata?.name, scope: current.metadata?.scope, labels: current.metadata?.labels }, spec: current.spec })}
              </pre>
            </div>
          ) : (
            <Empty>Pick a resource to see its YAML.</Empty>
          )}
        </div>
      )}
    </>
  );
}
