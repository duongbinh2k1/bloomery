import { useQuery } from "@tanstack/react-query";
import type { Timestamp } from "@bufbuild/protobuf/wkt";
import type { ApproverMetricsResponse, MetricValue } from "@gen/metrics_pb";
import { api } from "../api";
import { ErrorNote } from "../components/ui";
import { summarize } from "../lib/attention";
import { duration, percent } from "../lib/format";

export interface ApproverFilter {
  project: string;
  workflow: string;
  pack: string;
  since?: Timestamp;
}

/**
 * ApproverPanel shows how approvals were decided in the filter's runs (ADR
 * 0059). The server serves it to org-admins only; callers render it for
 * them only.
 */
export function ApproverPanel({ filter, range }: { filter: ApproverFilter; range: string }) {
  const q = useQuery({
    queryKey: ["metrics-approvers", filter.project, filter.workflow, filter.pack, range],
    queryFn: () => api.metrics.approverMetrics(filter),
  });
  return (
    <section aria-label="Review attention" className="attention">
      <ErrorNote error={q.error} />
      {q.data && <ApproverTable data={q.data} />}
    </section>
  );
}

/** ApproverTable renders the per-approver metrics, in name order: no ranking. */
export function ApproverTable({ data }: { data: ApproverMetricsResponse }) {
  const rows = data.approvers;
  const all = summarize(rows);
  const quick = Number(data.quickSuccessionSeconds);
  return (
    <>
      <div className="panel-head">
        <h2>
          Review attention <span className="note">org-admins only</span>
        </h2>
      </div>
      <p className="note attention-lede">
        How approval steps are decided, to calibrate them: a step approved in seconds without a word may need a different
        reviewer, a clearer request or no person at all. These figures are not a measure of the people who decide.
      </p>
      {rows.length === 0 ? (
        <p className="note table-note">No decisions in this range.</p>
      ) : (
        <div className="table-wrap">
          <table className="ledger">
            <thead>
              <tr>
                <th scope="col">Approver</th>
                <th scope="col" className="num">Decisions</th>
                <th scope="col" className="num">Time to decide p50</th>
                <th scope="col" className="num">Rejected</th>
                <th scope="col" className="num">Approved without comment</th>
                <th scope="col" className="num" title={`Approved less than ${quick} s after the same person's previous decision`}>
                  Approved in quick succession
                </th>
              </tr>
            </thead>
            <tbody>
              {rows.map((a) => (
                <tr key={a.user}>
                  <th scope="row" className="strong">
                    {a.user}
                  </th>
                  <td className="num">{a.decisions.toString()}</td>
                  <td className="num">{cell(a.decideSeconds, duration)}</td>
                  <td className="num">{cell(a.rejectRate, percent)}</td>
                  <td className="num">{cell(a.noCommentRate, percent)}</td>
                  <td className="num">{cell(a.quickRate, percent)}</td>
                </tr>
              ))}
            </tbody>
            <tfoot>
              <tr>
                <th scope="row">All {all.approvers} approvers</th>
                <td className="num">{all.decisions}</td>
                <td className="num">—</td>
                <td className="num">{opt(all.rejectRate)}</td>
                <td className="num">{opt(all.noCommentRate)}</td>
                <td className="num">{opt(all.quickRate)}</td>
              </tr>
            </tfoot>
          </table>
        </div>
      )}
      <p className="note table-note">
        Time to decide runs from the visit starting to wait for approval. Quick succession: less than {quick} s after the same
        person&apos;s previous decision, in any run.
      </p>
    </>
  );
}

function cell(v: MetricValue | undefined, fmt: (x: number) => string): string {
  return v ? fmt(v.value) : "—";
}

function opt(v: number | undefined): string {
  return v === undefined ? "—" : percent(v);
}
