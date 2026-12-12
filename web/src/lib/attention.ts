/**
 * Reviewer attention (ADR 0059): how approvals were decided, to calibrate
 * approval steps rather than to rate the people who decide them.
 */

/** The fields of one approver's metrics the summary reads. */
export interface ApproverCounts {
  decisions: bigint;
  approvals: bigint;
  rejections: bigint;
  approvalsWithoutComment: bigint;
  quickApprovals: bigint;
}

/** Totals across approvers; a rate is undefined without samples. */
export interface AttentionSummary {
  approvers: number;
  decisions: number;
  approvals: number;
  rejectRate?: number;
  noCommentRate?: number;
  quickRate?: number;
}

function share(part: number, whole: number): number | undefined {
  return whole > 0 ? part / whole : undefined;
}

/**
 * summarize totals the decisions of every approver, so the page leads with
 * what the approval steps look like as a whole: rates are over all
 * decisions (rejections) or all approvals (no comment, quick succession),
 * not averages of per-person rates.
 */
export function summarize(rows: readonly ApproverCounts[]): AttentionSummary {
  let decisions = 0;
  let approvals = 0;
  let rejections = 0;
  let noComment = 0;
  let quick = 0;
  for (const r of rows) {
    decisions += Number(r.decisions);
    approvals += Number(r.approvals);
    rejections += Number(r.rejections);
    noComment += Number(r.approvalsWithoutComment);
    quick += Number(r.quickApprovals);
  }
  return {
    approvers: rows.length,
    decisions,
    approvals,
    rejectRate: share(rejections, decisions),
    noCommentRate: share(noComment, approvals),
    quickRate: share(quick, approvals),
  };
}
