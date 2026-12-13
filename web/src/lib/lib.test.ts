import { describe, expect, it } from "vitest";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { duration, percent, until, usd } from "./format";
import { layout } from "./graph";
import { fields, values } from "./schemaForm";
import { runChip, terminal, tone } from "./status";

describe("layout", () => {
  it("layers by longest forward path and marks loops as back edges", () => {
    const l = layout({
      start: "design",
      nodes: [
        { key: "check", type: "gate" },
        { key: "design", type: "agent" },
        { key: "review", type: "human" },
        { key: "ship", type: "action" },
      ],
      edges: [
        { from: "design", to: "check", kind: "next" },
        { from: "check", to: "review", kind: "then" },
        { from: "check", to: "design", kind: "else" },
        { from: "review", to: "ship", kind: "next" },
        { from: "review", to: "design", kind: "reject" },
        { from: "design", to: "ship", kind: "next" },
      ],
    });
    const at = Object.fromEntries(l.nodes.map((n) => [n.key, n.layer]));
    expect(at).toEqual({ design: 0, check: 1, review: 2, ship: 3 });
    expect(l.edges.filter((e) => e.back).map((e) => e.kind).sort()).toEqual(["else", "reject"]);
    expect(l.width).toBeGreaterThan(0);
  });

  it("puts unreachable nodes after the reachable ones", () => {
    const l = layout({ start: "a", nodes: [{ key: "a", type: "gate" }, { key: "orphan", type: "wait" }], edges: [] });
    expect(l.nodes.find((n) => n.key === "orphan")?.layer).toBe(1);
  });
});

describe("schema forms", () => {
  const schema = {
    type: "object",
    required: ["env", "replicas"],
    properties: {
      env: { type: "string", enum: ["staging", "prod"], title: "Environment" },
      replicas: { type: "integer" },
      note: { type: "string" },
      dry: { type: "boolean" },
      extra: { type: "object" },
    },
  };

  it("derives field kinds", () => {
    const fs = fields(schema);
    expect(fs.map((f) => [f.name, f.kind, f.required])).toEqual([
      ["env", "enum", true],
      ["replicas", "integer", true],
      ["note", "string", false],
      ["dry", "boolean", false],
      ["extra", "json", false],
    ]);
    expect(fs[0].title).toBe("Environment");
  });

  it("coerces and reports errors", () => {
    const fs = fields(schema);
    expect(values(fs, { env: "prod", replicas: "3", note: "", dry: true, extra: '{"a":1}' })).toEqual({
      values: { env: "prod", replicas: 3, dry: true, extra: { a: 1 } },
      errors: {},
    });
    expect(values(fs, { replicas: "1.5", extra: "{" }).errors).toEqual({ env: "required", replicas: "must be an integer", extra: "must be JSON" });
  });
});

describe("format", () => {
  it("formats durations, money and shares", () => {
    expect(duration(42)).toBe("42s");
    const now = new Date("2026-12-12T10:00:00Z");
    expect(until(timestampFromDate(new Date("2026-12-12T12:04:00Z")), now)).toBe("in 2h 4m");
    expect(until(timestampFromDate(new Date("2026-12-12T09:59:00Z")), now)).toBe("due");
    expect(until(undefined, now)).toBe("—");
    expect(duration(185)).toBe("3m 5s");
    expect(duration(7440)).toBe("2h 4m");
    expect(duration(90000)).toBe("1d 1h");
    expect(usd(0.004)).toBe("$0.0040");
    expect(usd(12.5)).toBe("$12.50");
    expect(percent(0.756)).toBe("76%");
  });

  it("maps states to tones", () => {
    expect(tone("waiting_approval")).toBe("wait");
    expect(tone("blocked")).toBe("block");
    expect(tone("unknown")).toBe("idle");
    expect(terminal("canceled")).toBe(true);
    expect(terminal("running")).toBe(false);
  });
});

describe("runChip", () => {
  it("shows held and canceling runs as such", () => {
    expect(runChip({ status: "running", cancelRequested: false, heldReason: "" })).toEqual({ status: "running" });
    expect(runChip({ status: "pending", cancelRequested: false, heldReason: "corrupt run state" })).toEqual({ status: "blocked", text: "held" });
    expect(runChip({ status: "running", cancelRequested: true, heldReason: "x" })).toEqual({ status: "blocked", text: "held" });
    expect(runChip({ status: "running", cancelRequested: true, heldReason: "" })).toEqual({ status: "running", text: "canceling" });
    expect(runChip({ status: "canceled", cancelRequested: true, heldReason: "" })).toEqual({ status: "canceled" });
  });
});
