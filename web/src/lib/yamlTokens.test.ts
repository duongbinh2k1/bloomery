import { describe, expect, it } from "vitest";
import { tokens } from "./yamlTokens";

describe("yaml tokens", () => {
  const lines = ["spec:", "  start: design", "  - key: review", "    count: 2", "    ok: true", "  # note", "  - plain item", "  prompt: |", "text without colon"];
  it("joins back to the original line", () => {
    for (const l of lines) expect(tokens(l).map((t) => t.text).join("")).toBe(l);
  });
  it("classifies keys and values", () => {
    expect(tokens("  start: design").map((t) => t.kind)).toEqual(["plain", "key", "punct", "plain", "str"]);
    expect(tokens("    count: 2").at(-1)).toEqual({ kind: "num", text: "2" });
    expect(tokens("  # note")[0].kind).toBe("comment");
    expect(tokens("  - plain item").map((t) => t.kind)).toEqual(["punct", "str"]);
  });
});
