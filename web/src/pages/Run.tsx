import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo, useState } from "react";
import { Link, useParams } from "react-router-dom";
import type { GetRunResponse, NodeInstance } from "@gen/run_pb";
import { api, idem } from "../api";
import { Graph } from "../components/Graph";
import { Chip, ErrorNote, PageHead, Tabs } from "../components/ui";
import { shortId, span, usd, when } from "../lib/format";
import { terminal } from "../lib/status";
import { ArtifactsTab, EvidenceTab, SignalTab, TasksTab } from "./RunTabs";

type Tab = "nodes" | "tasks" | "artifacts" | "evidence" | "signal";

export function RunPage() {
  const { id = "" } = useParams();
  const qc = useQueryClient();
  const [tab, setTab] = useState<Tab>("nodes");
  const [selected, setSelected] = useState<string>();
  const run = useQuery({
    queryKey: ["run", id],
    queryFn: () => api.runs.getRun({ id }),
    // The watch stream below pushes updates; polling is the fallback.
    refetchInterval: (q) => (q.state.data?.run && terminal(q.state.data.run.status) ? false : 4_000),
  });
  useWatch(id, (res) => qc.setQueryData(["run", id], res));

  const r = run.data?.run;
  const cancel = useMutation({
    mutationFn: () => api.runs.cancelRun({ id, reason: "canceled from the UI" }, idem()),
    onSuccess: (res) => qc.setQueryData(["run", id], { run: res.run } as GetRunResponse),
  });

  if (!r) {
    return (
      <>
        <PageHead eyebrow="Run" title={shortId(id)} />
        <ErrorNote error={run.error} />
      </>
    );
  }
  const waiting = r.nodes.filter((n) => n.status === "waiting_approval" || n.status === "blocked");
  return (
    <>
      <div className="run-head">
        <PageHead eyebrow={`${r.project} · run ${shortId(r.id)}`} title={r.workflow} />
        <div className="row">
          <Chip status={r.status} />
          {!terminal(r.status) && (
            <button className="btn danger small" onClick={() => cancel.mutate()} disabled={cancel.isPending || r.cancelRequested}>
              {r.cancelRequested ? "Canceling…" : "Cancel run"}
            </button>
          )}
        </div>
      </div>
      <ErrorNote error={cancel.error} />
      {r.error && (
        <div className="error">
          <strong>{r.error.code}</strong> {r.error.message}
        </div>
      )}
      {waiting.length > 0 && (
        <p className="note">
          {waiting.map((n) => n.key).join(", ")} {waiting.length === 1 ? "is" : "are"} waiting for a person — <Link to={`/inbox`}>open the inbox</Link>.
        </p>
      )}
      <dl className="facts">
        <Fact k="Triggered by" v={<span className="mono">{r.triggeredBy}</span>} />
        <Fact k="Branch" v={<span className="mono">{r.branch}</span>} />
        <Fact k="Created" v={when(r.createdAt)} />
        <Fact k="Took" v={span(r.startedAt ?? r.createdAt, r.finishedAt)} />
        <Fact k="Cost" v={usd(r.costUsd)} />
        <Fact k="Budget" v={r.budgetUsd !== undefined ? usd(r.budgetUsd) : "policy"} />
      </dl>

      <section className="section">
        <h3>
          Graph <small>click a node to see its activations</small>
        </h3>
        {r.graph && <Graph graph={r.graph} nodes={r.nodes} selected={selected} onSelect={(k) => setSelected((s) => (s === k ? undefined : k))} />}
      </section>

      <section className="section">
        <Tabs<Tab>
          value={tab}
          onChange={setTab}
          tabs={[
            ["nodes", "Nodes"],
            ["tasks", "Tasks & logs"],
            ["artifacts", "Artifacts"],
            ["evidence", "Evidence"],
            ["signal", "Signal"],
          ]}
        />
        {tab === "nodes" && <NodesTab nodes={r.nodes} selected={selected} />}
        {tab === "tasks" && <TasksTab runId={r.id} nodes={r.nodes} live={!terminal(r.status)} />}
        {tab === "artifacts" && <ArtifactsTab runId={r.id} />}
        {tab === "evidence" && <EvidenceTab runId={r.id} done={terminal(r.status)} />}
        {tab === "signal" && <SignalTab runId={r.id} nodes={r.nodes} done={terminal(r.status)} />}
      </section>
    </>
  );
}

function Fact({ k, v }: { k: string; v: React.ReactNode }) {
  return (
    <div className="fact">
      <dt>{k}</dt>
      <dd>{v}</dd>
    </div>
  );
}

/** useWatch follows WatchRun's server stream until the run ends. */
function useWatch(id: string, onUpdate: (res: GetRunResponse) => void) {
  useEffect(() => {
    const ctl = new AbortController();
    void (async () => {
      try {
        for await (const res of api.runs.watchRun({ id }, { signal: ctl.signal })) {
          if (res.run) onUpdate({ run: res.run } as GetRunResponse);
        }
      } catch {
        // Polling in RunPage takes over (stream cut, server restart, …).
      }
    })();
    return () => ctl.abort();
  }, [id]);
}

function NodesTab({ nodes, selected }: { nodes: NodeInstance[]; selected?: string }) {
  const shown = useMemo(() => (selected ? nodes.filter((n) => n.key === selected || nodes.find((p) => p.id === n.parentId)?.key === selected) : nodes), [nodes, selected]);
  const [open, setOpen] = useState<string>();
  return (
    <table className="ledger">
      <thead>
        <tr>
          <th>Node</th>
          <th>Type</th>
          <th>Status</th>
          <th className="num">Took</th>
          <th className="num">Cost</th>
          <th>Outputs</th>
        </tr>
      </thead>
      <tbody>
        {shown.map((n) => (
          <tr key={n.id} className={open === n.id ? "selected" : undefined}>
            <td>
              <span className="mono">{n.key}</span>
              {n.visit > 1 && <span className="note"> v{n.visit}</span>}
              {n.itemIndex !== undefined && <span className="note"> item {n.itemIndex}</span>}
              {n.feedback && <div className="feedback">{n.feedback}</div>}
              {n.error && (
                <div className="note">
                  <strong>{n.error.code}</strong> {n.error.message}
                </div>
              )}
            </td>
            <td>{n.type}</td>
            <td>
              <Chip status={n.status} />
            </td>
            <td className="num">{span(n.startedAt ?? n.readyAt, n.finishedAt)}</td>
            <td className="num">{n.costUsd ? usd(n.costUsd) : "—"}</td>
            <td>
              {n.outputs && Object.keys(n.outputs).length > 0 ? (
                open === n.id ? (
                  <>
                    <OutputLinks outputs={n.outputs} />
                    <pre className="doc">{JSON.stringify(n.outputs, null, 2)}</pre>
                    <button className="btn small ghost" onClick={() => setOpen(undefined)}>
                      Hide
                    </button>
                  </>
                ) : (
                  <button className="btn small" onClick={() => setOpen(n.id)}>
                    {Object.keys(n.outputs).slice(0, 3).join(", ")}
                    {Object.keys(n.outputs).length > 3 ? "…" : ""}
                  </button>
                )
              ) : (
                <span className="note">—</span>
              )}
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}

/** Links found in outputs (e.g. the merge request of scm.openMergeRequest). */
function OutputLinks({ outputs }: { outputs: Record<string, unknown> }) {
  const links = Object.entries(outputs).filter(([, v]) => typeof v === "string" && /^https?:\/\//.test(v)) as [string, string][];
  if (links.length === 0) return null;
  return (
    <p>
      {links.map(([k, v]) => (
        <a key={k} href={v} target="_blank" rel="noreferrer noopener">
          {k} ↗
        </a>
      ))}
    </p>
  );
}
