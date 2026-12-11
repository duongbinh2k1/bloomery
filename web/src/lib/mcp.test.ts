import { create } from "@bufbuild/protobuf";
import { McpServerReviewSchema } from "@gen/resource_pb";
import { describe, expect, it } from "vitest";
import { mcpTarget, mcpWaitingOnMe } from "./mcp";

const s = (o: Partial<{ scope: string; name: string; state: string; canApprove: boolean }>) =>
  create(McpServerReviewSchema, { scope: "org", name: "x", state: "pending", canApprove: true, ...o });

describe("mcpWaitingOnMe", () => {
  it("keeps pending servers the caller may approve, sorted", () => {
    const got = mcpWaitingOnMe([s({ name: "b" }), s({ name: "a" }), s({ name: "c", canApprove: false }), s({ name: "d", state: "approved" })]);
    expect(got.map((x) => x.name)).toEqual(["a", "b"]);
  });
});

describe("mcpTarget", () => {
  it("shows the URL or the command", () => {
    expect(mcpTarget({ transport: "http", url: "https://x", command: [] })).toBe("https://x");
    expect(mcpTarget({ transport: "stdio", url: "", command: ["mcp-fs", "."] })).toBe("mcp-fs .");
  });
});
