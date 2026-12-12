import { describe, expect, it } from "vitest";
import { tabOf } from "./runTab";

describe("tabOf", () => {
  it("reads the tab from the URL", () => {
    expect(tabOf("evidence")).toBe("evidence");
    expect(tabOf("signal")).toBe("signal");
  });
  it("falls back to the graph", () => {
    expect(tabOf(null)).toBe("nodes");
    expect(tabOf("")).toBe("nodes");
    expect(tabOf("Evidence")).toBe("nodes");
    expect(tabOf("toString")).toBe("nodes");
  });
});
