import { describe, expect, it } from "vitest";
import { parsePref, resolveTheme } from "./theme";

describe("theme", () => {
  it("parses stored preferences, defaulting to system", () => {
    expect(parsePref("light")).toBe("light");
    expect(parsePref("dark")).toBe("dark");
    expect(parsePref(null)).toBe("system");
    expect(parsePref("neon")).toBe("system");
  });
  it("resolves system against the OS setting", () => {
    expect(resolveTheme("system", true)).toBe("dark");
    expect(resolveTheme("system", false)).toBe("light");
    expect(resolveTheme("light", true)).toBe("light");
    expect(resolveTheme("dark", false)).toBe("dark");
  });
});
