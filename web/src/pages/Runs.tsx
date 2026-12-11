import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useMemo, useRef, useState, type FormEvent } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import type { JsonObject } from "@bufbuild/protobuf";
import { api, errorText, idem } from "../api";
import { Chip, Empty, ErrorNote, PageHead } from "../components/ui";
import { ago, shortId, span, usd } from "../lib/format";

const STATUSES = ["", "pending", "running", "succeeded", "failed", "canceled"];

export function RunsPage() {
  const [params, setParams] = useSearchParams();
  const project = params.get("project") ?? "";
  const status = params.get("status") ?? "";
  const navigate = useNavigate();
  const [starting, setStarting] = useState(false);
  const projects = useProjects();

  const runs = useInfiniteQuery({
    queryKey: ["runs", project, status],
    queryFn: ({ pageParam }) => api.runs.listRuns({ project, status, pageSize: 50, pageToken: pageParam }),
    initialPageParam: "",
    getNextPageParam: (last) => last.nextPageToken || undefined,
    refetchInterval: 5_000,
  });
  const rows = runs.data?.pages.flatMap((p) => p.runs) ?? [];

  const set = (key: string, value: string) => {
    const next = new URLSearchParams(params);
    if (value) next.set(key, value);
    else next.delete(key);
    setParams(next, { replace: true });
  };

  return (
    <>
      <PageHead eyebrow="Ledger" title="Runs">
        <button className="btn ember" onClick={() => setStarting((s) => !s)} aria-expanded={starting}>
          {starting ? "Close" : "Start a run"}
        </button>
      </PageHead>
      {starting && <StartRun projects={projects} defaultProject={project} onStarted={(id) => navigate(`/runs/${id}`)} />}
      <div className="row" style={{ marginBottom: "var(--space-4)" }}>
        <label className="field">
          Project
          <select value={project} onChange={(e) => set("project", e.target.value)}>
            <option value="">All projects</option>
            {projects.map((p) => (
              <option key={p}>{p}</option>
            ))}
          </select>
        </label>
        <label className="field">
          Status
          <select value={status} onChange={(e) => set("status", e.target.value)}>
            {STATUSES.map((s) => (
              <option key={s} value={s}>
                {s || "Any status"}
              </option>
            ))}
          </select>
        </label>
      </div>
      <ErrorNote error={runs.error} />
      {runs.isSuccess && rows.length === 0 ? (
        <Empty>No runs yet. Start one, or apply a workflow first.</Empty>
      ) : (
        <table className="ledger">
          <thead>
            <tr>
              <th>Run</th>
              <th>Workflow</th>
              <th>Project</th>
              <th>Status</th>
              <th>By</th>
              <th>Started</th>
              <th className="num">Took</th>
              <th className="num">Cost</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((r) => (
              <tr key={r.id} className="link" onClick={() => navigate(`/runs/${r.id}`)}>
                <td>
                  <a className="mono" href={`/runs/${r.id}`} onClick={(e) => e.preventDefault()}>
                    {shortId(r.id)}
                  </a>
                </td>
                <td>{r.workflow}</td>
                <td>{r.project}</td>
                <td>
                  <Chip status={r.status} />
                  {r.cancelRequested && r.status === "running" && <span className="note"> canceling</span>}
                </td>
                <td className="mono">{r.triggeredBy}</td>
                <td>{ago(r.createdAt)}</td>
                <td className="num">{span(r.createdAt, r.finishedAt)}</td>
                <td className="num">{usd(r.costUsd)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {runs.hasNextPage && (
        <div className="row" style={{ justifyContent: "center", marginTop: "var(--space-4)" }}>
          <button className="btn" onClick={() => void runs.fetchNextPage()} disabled={runs.isFetchingNextPage}>
            Load older runs
          </button>
        </div>
      )}
    </>
  );
}

export function useProjects(): string[] {
  const q = useQuery({ queryKey: ["resources", "Project"], queryFn: () => api.resources.list({ kind: "Project", pageSize: 500 }) });
  return useMemo(() => (q.data?.resources ?? []).map((r) => r.metadata?.name ?? "").filter(Boolean).sort(), [q.data]);
}

function StartRun({ projects, defaultProject, onStarted }: { projects: string[]; defaultProject: string; onStarted: (id: string) => void }) {
  const qc = useQueryClient();
  const [project, setProject] = useState(defaultProject || projects[0] || "");
  const [workflow, setWorkflow] = useState("");
  const [inputs, setInputs] = useState("{}");
  const [inputError, setInputError] = useState("");
  const key = useRef(crypto.randomUUID());
  const workflows = useQuery({ queryKey: ["resources", "Workflow"], queryFn: () => api.resources.list({ kind: "Workflow", pageSize: 500 }) });
  const choices = (workflows.data?.resources ?? [])
    .filter((w) => !w.metadata?.scope.startsWith("project/") || w.metadata.scope === `project/${project}`)
    .map((w) => w.metadata?.name ?? "")
    .sort();
  const chosen = workflow && choices.includes(workflow) ? workflow : choices[0] ?? "";

  const start = useMutation({
    mutationFn: (parsed: JsonObject) => api.runs.startRun({ project, workflow: chosen, inputs: parsed }, idem(key.current)),
    onSuccess: (res) => {
      key.current = crypto.randomUUID();
      void qc.invalidateQueries({ queryKey: ["runs"] });
      if (res.run) onStarted(res.run.id);
    },
  });
  const submit = (e: FormEvent) => {
    e.preventDefault();
    try {
      const parsed = JSON.parse(inputs || "{}") as unknown;
      if (typeof parsed !== "object" || parsed === null || Array.isArray(parsed)) throw new Error("inputs must be a JSON object");
      setInputError("");
      start.mutate(parsed as JsonObject);
    } catch (err) {
      setInputError(errorText(err));
    }
  };
  return (
    <form className="panel stack" onSubmit={submit} style={{ marginBottom: "var(--space-6)" }}>
      <div className="row">
        <label className="field">
          Project
          <select value={project} onChange={(e) => setProject(e.target.value)} required>
            {projects.map((p) => (
              <option key={p}>{p}</option>
            ))}
          </select>
        </label>
        <label className="field">
          Workflow
          <select value={chosen} onChange={(e) => setWorkflow(e.target.value)} required>
            {choices.map((w) => (
              <option key={w}>{w}</option>
            ))}
          </select>
        </label>
      </div>
      <label className="field">
        Inputs (JSON)
        <textarea rows={3} value={inputs} onChange={(e) => setInputs(e.target.value)} spellCheck={false} />
      </label>
      {inputError && <div className="error">{inputError}</div>}
      <ErrorNote error={start.error} />
      <div>
        <button className="btn primary" disabled={!project || !chosen || start.isPending}>
          Start {chosen || "run"}
        </button>
      </div>
    </form>
  );
}
