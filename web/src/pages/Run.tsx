import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo, useState } from "react";
import { Link, useParams, useSearchParams } from "react-router-dom";
import type { GetRunResponse, NodeInstance } from "@gen/run_pb";
import { api, idem } from "../api";
import { Graph } from "../components/Graph";
import { Chip, ErrorNote, PageHead, Tabs } from "../components/ui";
import { shortId, span, usd, when } from "../lib/format";
import { type RunTab as Tab, tabOf } from "../lib/runTab";
import { runChip, terminal, tone } from "../lib/status";
import { ArtifactsTab, EvidenceTab, SignalTab, TasksTab } from "./RunTabs";


export function RunPage() {
  const { id = "" } = useParams();
  const qc = useQueryClient();
  const [params, setParams] = useSearchParams();
  const tab = tabOf(params.get("tab"));
  const setTab = (t: Tab) => {
    const next = new URLSearchParams(params);
    if (t === "nodes") next.delete("tab");
    else next.set("tab", t);
    setParams(next, { replace: true });
  };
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
  const resume = useMutation({
    mutationFn: () => api.runs.resumeRun({ id }, idem()),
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
  const top = r.nodes.filter((n) => !n.parentId);
  const focus = selected ?? (top.find((n) => tone(n.status) === "live") ?? top.find((n) => ["wait", "block", "bad"].includes(tone(n.status))) ?? top[top.length - 1])?.key;
  return (
    <>
      <header className="run-head">
        <div className="run-title">
          <span className="eyebrow">
            <Link to={`/runs?project=${encodeURIComponent(r.project)}`}>{r.project} / runs</Link> / <span className="mono">{shortId(r.id)}</span>
          </span>
          <div className="row" style={{ alignItems: "center" }}>
            <h1>{r.workflow}</h1>
            <Chip {...runChip(r)} />
          </div>
          <dl className="meta">
            <Fact k="by" v={r.triggeredBy} />
            {r.parentRunId && (
              <Fact
                k="subflow of"
                v={
                  <Link className="mono" to={`/runs/${r.parentRunId}`}>
                    {shortId(r.parentRunId)}
                  </Link>
                }
              />
            )}
            {r.source && (
              <Fact
                k="from"
                v={
                  r.untrustedInputs.length > 0 ? (
                    <span title={`Untrusted inputs: ${r.untrustedInputs.join(", ")}. Agents see them as data, never as instructions.`}>{r.source} · untrusted text</span>
                  ) : (
                    r.source
                  )
                }
              />
            )}
            <Fact k={terminal(r.status) ? "took" : "elapsed"} v={<span className="mono">{span(r.startedAt ?? r.createdAt, r.finishedAt)}</span>} />
            <Fact k="branch" v={<span className="mono">{r.branch || "—"}</span>} />
            <Fact k="created" v={when(r.createdAt)} />
            {r.outputs && Object.keys(r.outputs).length > 0 && <Fact k="outputs" v={<span className="mono">{JSON.stringify(r.outputs)}</span>} />}
          </dl>
        </div>
        <div className="run-actions">
          <Budget cost={r.costUsd} budget={r.budgetUsd} />
          <div className="row">
            {!terminal(r.status) && (
              <>
                <button className="btn" onClick={() => setTab("signal")}>
                  Send signal
                </button>
                {r.heldReason && (
                  <button className="btn" onClick={() => resume.mutate()} disabled={resume.isPending}>
                    Resume
                  </button>
                )}
                <button className="btn danger" onClick={() => cancel.mutate()} disabled={cancel.isPending || (r.cancelRequested && !r.heldReason)}>
                  {r.cancelRequested && !r.heldReason ? "Canceling…" : "Cancel run"}
                </button>
              </>
            )}
          </div>
        </div>
      </header>
      <ErrorNote error={cancel.error} />
      <ErrorNote error={resume.error} />
      {r.heldReason && !terminal(r.status) && (
        <div className="error" role="status">
          <strong>Held</strong> since {when(r.heldAt)}: the engine could not process this run, so it stopped here instead of failing it. {r.heldReason}
          <br />
          Once the cause is fixed (an upgrade, a data repair), an org-admin resumes it; cancelling also works.
        </div>
      )}
      {r.error && (
        <div className="error">
          <strong>{r.error.code}</strong> {r.error.message}
        </div>
      )}
      {waiting.length > 0 && (
        <p className="callout">
          {waiting.map((n) => n.key).join(", ")} {waiting.length === 1 ? "is" : "are"} waiting for a person. <Link to="/inbox">Open the inbox</Link>
        </p>
      )}

      <Tabs<Tab>
        value={tab}
        onChange={setTab}
        tabs={[
          ["nodes", "Graph"],
          ["tasks", "Tasks & logs"],
          ["artifacts", "Artifacts"],
          ["evidence", "Evidence"],
          ["signal", "Signal"],
        ]}
      />
      {tab === "nodes" && (
        <div className="stack">
          {r.graph && <Graph graph={r.graph} nodes={r.nodes} selected={focus} onSelect={(k) => setSelected(k)} />}
          {focus && (
            <div className="node-split">
              <NodePanel nodes={r.nodes} nodeKey={focus} />
              <div className="table-wrap">
                <NodesTab nodes={r.nodes} selected={focus} />
              </div>
            </div>
          )}
        </div>
      )}
      {tab === "tasks" && <TasksTab runId={r.id} nodes={r.nodes} live={!terminal(r.status)} />}
      {tab === "artifacts" && <ArtifactsTab runId={r.id} />}
      {tab === "evidence" && <EvidenceTab runId={r.id} done={terminal(r.status)} />}
      {tab === "signal" && <SignalTab runId={r.id} nodes={r.nodes} done={terminal(r.status)} />}
    </>
  );
}

function Budget({ cost, budget }: { cost: number; budget?: number }) {
  const share = budget ? Math.min(1, cost / budget) : 0;
  return (
    <div className="budget">
      <span className="budget-label">
        Budget
        <span className="mono">
          {usd(cost)} / {budget !== undefined ? usd(budget) : "policy"}
        </span>
      </span>
      {budget !== undefined && (
        <span className={`meter${share >= 0.9 ? " hot" : ""}`} role="meter" aria-valuemin={0} aria-valuemax={budget} aria-valuenow={cost} aria-label="Budget used">
          <span style={{ transform: `scaleX(${share})` }} />
        </span>
      )}
    </div>
  );
}

/** NodePanel sums up the latest activation of one node and, for foreach, its items. */
function NodePanel({ nodes, nodeKey }: { nodes: NodeInstance[]; nodeKey: string }) {
  const acts = nodes.filter((n) => n.key === nodeKey && !n.parentId);
  const n = acts.reduce<NodeInstance | undefined>((best, x) => (!best || x.visit > best.visit ? x : best), undefined);
  if (!n) {
    return (
      <section className="panel node-panel" aria-label={`Node ${nodeKey}`}>
        <h2>{nodeKey}</h2>
        <p className="note">Not reached yet.</p>
      </section>
    );
  }
  const items = nodes.filter((c) => c.parentId === n.id).sort((a, b) => (a.itemIndex ?? 0) - (b.itemIndex ?? 0));
  return (
    <section className="panel node-panel" aria-label={`Node ${nodeKey}`}>
      <div className="panel-head">
        <h2 className="mono">{n.key}</h2>
        <span className="note">{n.type}</span>
        <span className="aside">
          <Chip status={n.status} />
        </span>
      </div>
      <dl className="facts">
        <Fact k="Visit" v={<span className="mono">{n.visit}</span>} />
        <Fact k="Took" v={<span className="mono">{span(n.startedAt ?? n.readyAt, n.finishedAt)}</span>} />
        <Fact k="Cost" v={<span className="mono">{n.costUsd ? usd(n.costUsd) : "—"}</span>} />
      </dl>
      {n.feedback && <p className="feedback">{n.feedback}</p>}
      {n.queuedOn && <p className="hint">{waitingFor(n.queuedOn)}</p>}
      {n.changes && n.changes.fileCount > 0 && (
        <details className="hint">
          <summary>
            Changed {n.changes.fileCount} file{n.changes.fileCount === 1 ? "" : "s"} · +{String(n.changes.added)} −{String(n.changes.deleted)}
          </summary>
          <ul className="mono">
            {n.changes.files.map((f) => (
              <li key={f}>{f}</li>
            ))}
            {n.changes.truncated && <li>…</li>}
          </ul>
        </details>
      )}
      {n.childRunId && (
        <p className="hint">
          Runs as <Link className="mono" to={`/runs/${n.childRunId}`}>{shortId(n.childRunId)}</Link>
        </p>
      )}
      {n.error && (
        <div className="error">
          <strong>{n.error.code}</strong> {n.error.message}
        </div>
      )}
      {items.length > 0 && (
        <div className="stack" style={{ gap: "var(--space-2)" }}>
          <span className="hint">How the work was split · one task per item</span>
          <ol className="items">
            {items.map((c) => (
              <li key={c.id}>
                <span className="mono">item {c.itemIndex ?? "?"}</span>
                <Chip status={c.status} />
                <span className="mono note">{c.costUsd ? usd(c.costUsd) : ""}</span>
              </li>
            ))}
          </ol>
        </div>
      )}
      {n.outputs && Object.keys(n.outputs).length > 0 && (
        <details className="outputs">
          <summary>Outputs · {Object.keys(n.outputs).join(", ")}</summary>
          <OutputLinks outputs={n.outputs} />
          <pre className="doc">{JSON.stringify(n.outputs, null, 2)}</pre>
        </details>
      )}
    </section>
  );
}

/** Which runner a queued task waits for (ADR 0042). */
function waitingFor(p: { pool: string; labels: string[] }): string {
  return `Waiting for a runner in pool ${p.pool}` + (p.labels.length > 0 ? ` with labels ${p.labels.join(", ")}` : "");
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
              {n.queuedOn && <div className="note">{waitingFor(n.queuedOn)}</div>}
              {n.childRunId && (
                <div className="note">
                  run <Link className="mono" to={`/runs/${n.childRunId}`}>{shortId(n.childRunId)}</Link>
                </div>
              )}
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
