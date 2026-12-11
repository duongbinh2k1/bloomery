import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { useMemo, useState } from "react";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import type { Run } from "@gen/run_pb";
import { api } from "../api";
import { PlayIcon, SearchIcon } from "../components/icons";
import { StartRunDialog } from "../components/StartRun";
import { Chip, Empty, ErrorNote, PageHead } from "../components/ui";
import { ago, shortId, span, toDate, usd } from "../lib/format";

const STATUSES: [string, string][] = [
  ["", "All"],
  ["running", "Running"],
  ["pending", "Pending"],
  ["succeeded", "Succeeded"],
  ["failed", "Failed"],
  ["canceled", "Canceled"],
];
const DAY_MS = 86_400_000;

export function RunsPage() {
  const [params, setParams] = useSearchParams();
  const project = params.get("project") ?? "";
  const status = params.get("status") ?? "";
  const starting = params.has("start");
  const navigate = useNavigate();
  const [query, setQuery] = useState("");
  const projects = useProjects();

  const runs = useInfiniteQuery({
    queryKey: ["runs", project, status],
    queryFn: ({ pageParam }) => api.runs.listRuns({ project, status, pageSize: 50, pageToken: pageParam }),
    initialPageParam: "",
    getNextPageParam: (last) => last.nextPageToken || undefined,
    refetchInterval: 5_000,
  });
  const rows = useMemo(() => runs.data?.pages.flatMap((p) => p.runs) ?? [], [runs.data]);
  const shown = useMemo(() => filterRuns(rows, query), [rows, query]);

  /** set writes a search param; null removes it. */
  const set = (key: string, value: string | null) => {
    const next = new URLSearchParams(params);
    if (value === null) next.delete(key);
    else next.set(key, value);
    setParams(next, { replace: true });
  };

  return (
    <>
      <PageHead eyebrow={`${project || "All projects"} / runs`} title="Runs">
        <label className="search">
          <SearchIcon size={15} />
          <input type="search" value={query} onChange={(e) => setQuery(e.target.value)} placeholder="Filter by id, workflow or person" aria-label="Filter runs" />
        </label>
        <button className="btn primary" onClick={() => set("start", "")}>
          <PlayIcon /> Start run
        </button>
      </PageHead>

      <Summary project={project} rows={rows} />

      <div className="toolbar">
        <div className="segmented" role="group" aria-label="Filter by status">
          {STATUSES.map(([value, text]) => (
            <button key={value} aria-pressed={status === value} onClick={() => set("status", value || null)}>
              {text}
            </button>
          ))}
        </div>
        <label className="field inline">
          <span className="sr-only">Project</span>
          <select value={project} onChange={(e) => set("project", e.target.value || null)} aria-label="Project">
            <option value="">All projects</option>
            {projects.map((p) => (
              <option key={p}>{p}</option>
            ))}
          </select>
        </label>
      </div>

      <ErrorNote error={runs.error} />
      {runs.isSuccess && rows.length === 0 ? (
        <Empty>
          No runs yet. <button className="btn small" onClick={() => set("start", "")}>Start the first one</button>
        </Empty>
      ) : (
        <div className="table-wrap">
          <table className="ledger">
            <thead>
              <tr>
                <th scope="col">Run</th>
                <th scope="col">Workflow</th>
                <th scope="col">Status</th>
                <th scope="col">Started by</th>
                <th scope="col">Started</th>
                <th scope="col" className="num">Duration</th>
                <th scope="col" className="num">Cost</th>
              </tr>
            </thead>
            <tbody>
              {shown.map((r) => (
                <tr key={r.id} className="link" onClick={() => navigate(`/runs/${r.id}`)}>
                  <th scope="row">
                    <a className="mono" href={`/runs/${r.id}`} onClick={(e) => e.preventDefault()}>
                      {shortId(r.id)}
                    </a>
                  </th>
                  <td>
                    <span className="strong">{r.workflow}</span>
                    <span className="sub">{r.project}</span>
                  </td>
                  <td>
                    <Chip status={r.cancelRequested && r.status === "running" ? "running" : r.status} text={r.cancelRequested && r.status === "running" ? "canceling" : undefined} />
                  </td>
                  <td>{r.triggeredBy}</td>
                  <td>{ago(r.createdAt)}</td>
                  <td className="num">{span(r.startedAt ?? r.createdAt, r.finishedAt)}</td>
                  <td className="num">{usd(r.costUsd)}</td>
                </tr>
              ))}
            </tbody>
          </table>
          {shown.length === 0 && <p className="note table-note">No loaded run matches “{query}”.</p>}
        </div>
      )}
      <div className="row" style={{ justifyContent: "space-between", marginTop: "var(--space-3)" }}>
        <span className="note">
          Showing {shown.length} of {rows.length} loaded
        </span>
        {runs.hasNextPage && (
          <button className="btn small" onClick={() => void runs.fetchNextPage()} disabled={runs.isFetchingNextPage}>
            Load older runs
          </button>
        )}
      </div>

      {starting && <StartRunDialog projects={projects} defaultProject={project} onClose={() => set("start", null)} onStarted={(id) => navigate(`/runs/${id}`)} />}
    </>
  );
}

/** filterRuns keeps the runs whose id, workflow, project or starter contains q. */
export function filterRuns(rows: Run[], q: string): Run[] {
  const needle = q.trim().toLowerCase();
  if (!needle) return rows;
  return rows.filter((r) => [r.id, r.workflow, r.project, r.triggeredBy].some((v) => v.toLowerCase().includes(needle)));
}

function Summary({ project, rows }: { project: string; rows: Run[] }) {
  const inbox = useQuery({ queryKey: ["inbox", project], queryFn: () => api.inbox.listInbox({ project }), refetchInterval: 10_000 });
  const items = inbox.data?.items ?? [];
  const now = Date.now();
  const live = rows.filter((r) => r.status === "running" || r.status === "pending").length;
  const done = rows.filter((r) => r.status === "succeeded" && now - (toDate(r.finishedAt)?.getTime() ?? 0) < DAY_MS).length;
  return (
    <section className="stats" aria-label="Summary">
      <Stat tone="live" label="Running" value={live} />
      <Stat tone="wait" label="Waiting on you" value={items.filter((i) => i.kind !== "budget").length} href="/inbox" />
      <Stat tone="block" label="Blocked by budget" value={items.filter((i) => i.kind === "budget").length} href="/inbox" />
      <Stat tone="ok" label="Succeeded · 24h" value={done} />
    </section>
  );
}

function Stat({ tone, label, value, href }: { tone: string; label: string; value: number; href?: string }) {
  const body = (
    <>
      <span className="stat-label">
        <span className={`dot ${tone}`} aria-hidden="true" />
        {label}
      </span>
      <span className="stat-value">{value}</span>
    </>
  );
  return href ? (
    <Link className="stat" to={href}>
      {body}
    </Link>
  ) : (
    <div className="stat">{body}</div>
  );
}

export function useProjects(): string[] {
  const q = useQuery({ queryKey: ["resources", "Project"], queryFn: () => api.resources.list({ kind: "Project", pageSize: 500 }) });
  return useMemo(() => (q.data?.resources ?? []).map((r) => r.metadata?.name ?? "").filter(Boolean).sort(), [q.data]);
}
