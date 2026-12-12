import { describe, expect, it } from "vitest";
import { summarize, type ApproverCounts } from "./attention";

const row = (decisions: number, approvals: number, noComment: number, quick: number): ApproverCounts => ({
  decisions: BigInt(decisions),
  approvals: BigInt(approvals),
  rejections: BigInt(decisions - approvals),
  approvalsWithoutComment: BigInt(noComment),
  quickApprovals: BigInt(quick),
});

describe("summarize", () => {
  it("has no rates without decisions", () => {
    expect(summarize([])).toEqual({ approvers: 0, decisions: 0, approvals: 0 });
  });

  it("totals decisions rather than averaging people's rates", () => {
    // One person decided 9 times, another once: the busy one weighs more.
    const s = summarize([row(9, 8, 4, 2), row(1, 0, 0, 0)]);
    expect(s.approvers).toBe(2);
    expect(s.decisions).toBe(10);
    expect(s.approvals).toBe(8);
    expect(s.rejectRate).toBeCloseTo(0.2);
    expect(s.noCommentRate).toBeCloseTo(0.5);
    expect(s.quickRate).toBeCloseTo(0.25);
  });

  it("leaves approval rates unset when there were only rejections", () => {
    const s = summarize([row(3, 0, 0, 0)]);
    expect(s.rejectRate).toBe(1);
    expect(s.noCommentRate).toBeUndefined();
    expect(s.quickRate).toBeUndefined();
  });
});
