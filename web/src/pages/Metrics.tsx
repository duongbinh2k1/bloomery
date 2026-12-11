import { useQuery } from "@tanstack/react-query";
import { useSearchParams } from "react-router-dom";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import type { MetricValue } from "@gen/metrics_pb";
import { api } from "../api";
import { useMe } from "../auth";
import { ErrorNote, PageHead } from "../components/ui";
import { duration, percent, usd } from "../lib/format";
import { useProjects } from "./Runs";

const RANGES: [string, string, number][] = [
  ["7d", "Last 7 days", 7],
  ["30d", "Last 30 days", 30],
  ["90d", "Last 90 days", 90],
  ["all", "All time", 0],
];

export function MetricsPage() {
  const me = useMe();
  const projects = useProjects();
  const [params, setParams] = useSearchParams();
  const project = params.get("project") ?? (me.orgAdmin ? "" : projects[0] ?? "");
  const workflow = params.get("workflow") ?? "";
  const pack = params.get("pack") ?? "";
  const range = params.get("range") ?? "30d";
  const days = RANGES.find((r) => r[0] === range)?.[2] ?? 30;
  const since = days ? timestampFromDate(new Date(Date.now() - days * 86_400_000)) : undefined;

  const m = useQuery({
    queryKey: ["metrics", project, workflow, pack, range],
    queryFn: () => api.metrics.processMetrics({ project, workflow, pack, since }),
    enabled: me.orgAdmin || project !== "",
  });
  const set = (k: string, v: string) => {
    const next = new URLSearchParams(params);
    if (v) next.set(k, v);
    else next.delete(k);
    setParams(next, { replace: true });
  };
  const d = m.data;
  return (
    <>
      <PageHead eyebrow="Process (DESIGN §22.2)" title="Metrics" />
      <div className="row" style={{ marginBottom: "var(--space-6)" }}>
        <label className="field">
          Project
          <select value={project} onChange={(e) => set("project", e.target.value)}>
            {me.orgAdmin && <option value="">All projects</option>}
            {projects.map((p) => (
              <option key={p}>{p}</option>
            ))}
          </select>
        </label>
        <label className="field">
          Workflow
          <input value={workflow} onChange={(e) => set("workflow", e.target.value)} placeholder="any" />
        </label>
        <label className="field">
          Pack
          <input value={pack} onChange={(e) => set("pack", e.target.value)} placeholder="any" />
        </label>
        <label className="field">
          Range
          <select value={range} onChange={(e) => set("range", e.target.value)}>
            {RANGES.map(([k, text]) => (
              <option key={k} value={k}>
                {text}
              </option>
            ))}
          </select>
        </label>
      </div>
      <ErrorNote error={m.error} />
      {d && (
        <>
          <div className="metrics">
            <Metric label="First-pass rate" v={d.firstPassRate} fmt={percent} share hint="agent nodes accepted at visit 1" />
            <Metric label="Auto rate" v={d.autoRate} fmt={percent} share hint="nodes done without people" />
            <Metric label="Rework" v={d.reworkAvg} fmt={(x) => `${x.toFixed(1)}×`} hint="extra visits per looped node" />
            <Metric label="Approval wait" v={d.approvalWaitSeconds} fmt={duration} hint="median, waiting → decision" wide />
            <Metric label="Lead time" v={d.leadTimeSeconds} fmt={duration} hint="median, created → succeeded" wide />
          </div>
          <div className="metrics" style={{ marginTop: "var(--space-6)" }}>
            <Metric label="Cost per accepted run" v={d.costPerAcceptedUsd} fmt={usd} hint="total cost / runs with a merged MR" wide />
            <div className="metric wide">
              <div className="label">Runs</div>
              <div className="value">{d.runs.toString()}</div>
              <div className="note">
                {d.succeededRuns.toString()} succeeded · {d.acceptedRuns.toString()} merged · {usd(d.totalCostUsd)} spent
              </div>
            </div>
          </div>
        </>
      )}
    </>
  );
}

function Metric({ label, v, fmt, hint, share, wide }: { label: string; v?: MetricValue; fmt: (x: number) => string; hint: string; share?: boolean; wide?: boolean }) {
  return (
    <div className={`metric${wide ? " wide" : ""}`}>
      <div className="label">{label}</div>
      <div className={`value${v ? "" : " unset"}`}>{v ? fmt(v.value) : "—"}</div>
      {share && v && (
        <div className="meter" role="presentation">
          <span style={{ transform: `scaleX(${Math.min(1, Math.max(0, v.value))})` }} />
        </div>
      )}
      <div className="note">
        {hint}
        {v ? ` · n=${v.samples.toString()}` : " · no samples yet"}
      </div>
    </div>
  );
}
