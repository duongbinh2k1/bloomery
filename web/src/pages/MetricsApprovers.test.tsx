import { create } from "@bufbuild/protobuf";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { ApproverMetricsResponseSchema, ApproverMetricsSchema, MetricValueSchema } from "@gen/metrics_pb";
import { ApproverTable } from "./MetricsApprovers";

const value = (v: number, n: number) => create(MetricValueSchema, { value: v, samples: BigInt(n) });

const response = create(ApproverMetricsResponseSchema, {
  quickSuccessionSeconds: 60n,
  approvers: [
    create(ApproverMetricsSchema, {
      user: "lea",
      decisions: 4n,
      approvals: 3n,
      rejections: 1n,
      approvalsWithoutComment: 3n,
      quickApprovals: 0n,
      decideSeconds: value(265, 4),
      rejectRate: value(0.25, 4),
      noCommentRate: value(1, 3),
      quickRate: value(0, 3),
    }),
    create(ApproverMetricsSchema, {
      user: "zoe",
      decisions: 1n,
      approvals: 0n,
      rejections: 1n,
      rejectRate: value(1, 1),
    }),
  ],
});

const html = (data = response) => renderToStaticMarkup(<ApproverTable data={data} />);

describe("ApproverTable", () => {
  it("lists approvers in the server's (name) order with their figures", () => {
    const out = html();
    expect(out.indexOf(">lea<")).toBeGreaterThan(0);
    expect(out.indexOf(">lea<")).toBeLessThan(out.indexOf(">zoe<")); // zoe rejects more: still second
    expect(out).toContain("4m 25s"); // lea's time to decide
    expect(out).toContain("25%");
    expect(out).toContain("100%");
  });

  it("shows a dash for figures without samples", () => {
    const out = html();
    const at = out.indexOf(">zoe<");
    const zoe = out.slice(at, out.indexOf("</tr>", at));
    expect(zoe.match(/—/g)).toHaveLength(3); // time to decide, no comment, quick succession
  });

  it("totals all approvers by decision", () => {
    const out = html();
    expect(out).toContain("All 2 approvers");
    const foot = out.slice(out.indexOf("<tfoot>"));
    expect(foot).toContain(">5<"); // decisions
    expect(foot).toContain(">40%<"); // 2 rejections of 5 decisions
  });

  it("frames the figures as calibrating the process and states the quick window", () => {
    const out = html();
    expect(out).toContain("not a measure of the people who decide");
    expect(out).toContain("less than 60 s after the same person");
  });

  it("says when nobody decided", () => {
    const out = html(create(ApproverMetricsResponseSchema, { quickSuccessionSeconds: 60n }));
    expect(out).toContain("No decisions in this range.");
    expect(out).not.toContain("<table");
  });
});
