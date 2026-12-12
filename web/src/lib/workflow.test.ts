import { describe, expect, it } from "vitest";
import { matchCommands } from "../components/CommandPalette";
import { fields } from "./schemaForm";
import { approvals, inputsSchema, plan } from "./workflow";

const spec = {
  start: "spec",
  inputs: { requirement: { type: "string", required: true }, stories: { type: "array" } },
  nodes: {
    "open-mr": { type: "action", action: "scm.openMergeRequest" },
    build: { type: "foreach", maxParallel: 3, next: "open-mr" },
    check: { type: "gate", then: "review", else: "spec" },
    review: { type: "human", approvers: { role: "SA", count: 2 }, next: "build" },
    spec: { type: "agent", agent: "ba-writer", next: "check" },
    orphan: { type: "script", run: "make lint" },
  },
};

describe("plan", () => {
  it("follows start, next and then before listing unreached nodes", () => {
    expect(plan(spec).map((s) => s.key)).toEqual(["spec", "check", "review", "build", "open-mr", "orphan"]);
  });

  it("describes each node type", () => {
    const by = Object.fromEntries(plan(spec).map((s) => [s.key, s.detail]));
    expect(by.spec).toBe("agent ba-writer");
    expect(by.review).toBe("2 approvals by SA");
    expect(by.build).toBe("one task per item, 3 at once");
    expect(by["open-mr"]).toBe("scm.openMergeRequest");
    expect(plan({ start: "c", nodes: { c: { type: "subflow", workflow: "security-review" } } })[0].detail).toBe("runs workflow security-review");
  });

  it("stops on loops and tolerates a missing spec", () => {
    const loop = { start: "a", nodes: { a: { type: "gate", then: "b" }, b: { type: "agent", next: "a" } } };
    expect(plan(loop).map((s) => s.key)).toEqual(["a", "b"]);
    expect(plan(undefined)).toEqual([]);
  });

  it("counts approvals on the happy path", () => {
    expect(approvals(plan(spec), spec)).toBe(2);
  });
});

describe("inputsSchema", () => {
  it("maps workflow inputs to form fields", () => {
    const fs = fields(inputsSchema(spec));
    expect(fs.map((f) => [f.name, f.kind, f.required])).toEqual([
      ["requirement", "string", true],
      ["stories", "json", false],
    ]);
  });
});

describe("matchCommands", () => {
  const cmds = [
    { id: "a", label: "Start a run", to: "/runs?start=" },
    { id: "b", label: "Go to Runs", to: "/runs" },
    { id: "c", label: "Go to Inbox", to: "/inbox" },
  ];
  it("matches every word, case-insensitive", () => {
    expect(matchCommands(cmds, "RUN").map((c) => c.id)).toEqual(["a", "b"]);
    expect(matchCommands(cmds, "go inbox").map((c) => c.id)).toEqual(["c"]);
    expect(matchCommands(cmds, "  ")).toHaveLength(3);
  });
});
