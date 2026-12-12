import { useQuery } from "@tanstack/react-query";
import { useMemo } from "react";
import { useSearchParams } from "react-router-dom";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import type { MetricValue } from "@gen/metrics_pb";
import type { Run } from "@gen/run_pb";
import { api } from "../api";
import { useMe } from "../auth";
import { Donut, RunsChart } from "../components/charts";
import { ErrorNote, PageHead } from "../components/ui";
import { duration, percent, toDate, usd } from "../lib/format";
import { byDay, byWorkflow, outcomes } from "../lib/series";
import { ApproverPanel } from "./MetricsApprovers";
import { useProjects } from "./Runs";

const RANGES: [string, string, number][] = [
  ["7d", "7 days", 7],
  ["30d", "30 days", 30],
  ["90d", "90 days", 90],
  ["all", "All time", 0],
];
/** The charts read at most this many runs; the headline figures come from the server. */
const CHART_RUNS = 500;
const DAY_MS = 86_400_000;

export function MetricsPage() {
  const me = useMe();
  const projects = useProjects();
  const [params, setParams] = useSearchParams();
  const project = params.get("project") ?? (me.orgAdmin ? "" : projects[0] ?? "");
  const workflow = params.get("workflow") ?? "";
  const pack = params.get("pack") ?? "";
  const range = params.get("range") ?? "30d";
  const days = RANGES.find((r) => r[0] === range)?.[2] ?? 30;
  const sinceMs = days ? Date.now() - days * DAY_MS : 0;
  const since = days ? timestampFromDate(new Date(sinceMs)) : undefined;
  const enabled = me.orgAdmin || project !== "";

  const m = useQuery({
    queryKey: ["metrics", project, workflow, pack, range],
    queryFn: () => api.metrics.processMetrics({ project, workflow, pack, since }),
    enabled,
  });
  const recent = useQuery({
    queryKey: ["metrics-runs", project, range],
    queryFn: () => runsSince(project, sinceMs),
    enabled,
    refetchInterval: 30_000,
  });
  const runs = useMemo(() => (recent.data ?? []).filter((r) => !workflow || r.workflow === workflow), [recent.data, workflow]);
  const chartDays = Math.min(days || 30, 90);
  const series = useMemo(() => byDay(runs, chartDays), [runs, chartDays]);
  const flows = useMemo(() => byWorkflow(runs), [runs]);
  const out = useMemo(() => outcomes(runs), [runs]);

  const set = (k: string, v: string) => {
    const next = new URLSearchParams(params);
    if (v) next.set(k, v);
    else next.delete(k);
    setParams(next, { replace: true });
  };
  const d = m.data;
  return (
    <>
      <PageHead eyebrow={`${project || "All projects"}${workflow ? ` · ${workflow}` : ""}`} title="Metrics">
        <div className="segmented" role="group" aria-label="Time range">
          {RANGES.map(([k, text]) => (
            <button key={k} aria-pressed={range === k} onClick={() => set("range", k)}>
              {text}
            </button>
          ))}
        </div>
      </PageHead>
      <div className="toolbar">
        <select value={project} onChange={(e) => set("project", e.target.value)} aria-label="Project">
          {me.orgAdmin && <option value="">All projects</option>}
          {projects.map((p) => (
            <option key={p}>{p}</option>
          ))}
        </select>
        <input value={workflow} onChange={(e) => set("workflow", e.target.value)} placeholder="Any workflow" aria-label="Workflow" />
        <input value={pack} onChange={(e) => set("pack", e.target.value)} placeholder="Any pack" aria-label="Pack" />
      </div>
      <ErrorNote error={m.error ?? recent.error} />

      {d && (
        <section className="kpis" aria-label="Key metrics">
          <Kpi label="Lead time · p50" v={d.leadTimeSeconds} fmt={duration} hint="created → succeeded" />
          <Kpi label="First-pass rate" v={d.firstPassRate} fmt={percent} share hint="agent nodes accepted at visit 1" />
          <Kpi label="Autonomy" v={d.autoRate} fmt={percent} share hint="nodes done without people" />
          <Kpi label="Approval wait · p50" v={d.approvalWaitSeconds} fmt={duration} hint="waiting → decision" />
        </section>
      )}

      <div className="chart-row">
        <section className="panel chart-panel" aria-label="Runs per day">
          <div className="panel-head">
            <h2>
              Runs per day <span className="note">and lead time</span>
            </h2>
          </div>
          <RunsChart days={series} />
        </section>
        <section className="panel chart-panel" aria-label="Outcomes">
          <div className="panel-head">
            <h2>Outcomes</h2>
          </div>
          <Donut
            center={runs.length ? percent(out.succeeded / runs.length) : "—"}
            caption="succeeded"
            slices={[
              { label: "Succeeded", value: out.succeeded, color: "#3dd68c" },
              { label: "Failed", value: out.failed, color: "#ff5c5c" },
              { label: "Canceled", value: out.canceled, color: "#8f80d6" },
              { label: "Running", value: out.running, color: "#ff7a1a" },
            ]}
          />
          {d && (
            <dl className="tiles">
              <div>
                <dt>Rework</dt>
                <dd className="mono">{d.reworkAvg ? `${d.reworkAvg.value.toFixed(1)}×` : "—"}</dd>
              </div>
              <div>
                <dt>Cost per merged run</dt>
                <dd className="mono">{d.costPerAcceptedUsd ? usd(d.costPerAcceptedUsd.value) : "—"}</dd>
              </div>
            </dl>
          )}
        </section>
      </div>

      <div className="table-wrap">
        <table className="ledger">
          <thead>
            <tr>
              <th scope="col">Workflow</th>
              <th scope="col" className="num">Runs</th>
              <th scope="col" className="num">Succeeded</th>
              <th scope="col" className="num">Failed</th>
              <th scope="col" className="num">Lead time p50</th>
              <th scope="col" className="num">Cost</th>
            </tr>
          </thead>
          <tbody>
            {flows.map((w) => (
              <tr key={w.workflow} className="link" onClick={() => set("workflow", w.workflow)}>
                <th scope="row" className="strong">
                  {w.workflow}
                </th>
                <td className="num">{w.runs}</td>
                <td className="num">{percent(w.succeeded / w.runs)}</td>
                <td className="num">{w.failed}</td>
                <td className="num">{w.leadSeconds !== undefined ? duration(w.leadSeconds) : "—"}</td>
                <td className="num">{usd(w.costUsd)}</td>
              </tr>
            ))}
          </tbody>
        </table>
        {flows.length === 0 && recent.isSuccess && <p className="note table-note">No runs in this range.</p>}
      </div>
      <p className="note" style={{ marginTop: "var(--space-3)" }}>
        Headline figures come from the server{d ? ` (${d.runs.toString()} runs, ${usd(d.totalCostUsd)} spent)` : ""}. Charts and the table read the latest {CHART_RUNS} runs in range
        {recent.data && recent.data.length >= CHART_RUNS ? " and may leave older ones out" : ""}.
      </p>
      {me.orgAdmin && <ApproverPanel filter={{ project, workflow, pack, since }} range={range} />}
    </>
  );
}

/** runsSince pages through runs, newest first, until they are older than sinceMs. */
async function runsSince(project: string, sinceMs: number): Promise<Run[]> {
  const out: Run[] = [];
  let pageToken = "";
  for (;;) {
    const res = await api.runs.listRuns({ project, pageSize: 100, pageToken });
    for (const r of res.runs) {
      if (sinceMs && (toDate(r.createdAt)?.getTime() ?? 0) < sinceMs) return out;
      out.push(r);
      if (out.length >= CHART_RUNS) return out;
    }
    if (!res.nextPageToken) return out;
    pageToken = res.nextPageToken;
  }
}

function Kpi({ label, v, fmt, hint, share }: { label: string; v?: MetricValue; fmt: (x: number) => string; hint: string; share?: boolean }) {
  return (
    <div className="kpi">
      <span className="stat-label">{label}</span>
      <span className={`kpi-value mono${v ? "" : " unset"}`}>{v ? fmt(v.value) : "—"}</span>
      {share && v && (
        <span className="meter" role="presentation">
          <span style={{ transform: `scaleX(${Math.min(1, Math.max(0, v.value))})` }} />
        </span>
      )}
      <span className="note">
        {hint}
        {v ? ` · n=${v.samples.toString()}` : " · no samples yet"}
      </span>
    </div>
  );
}
