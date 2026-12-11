import { describe, expect, it } from "vitest";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { sortTokens, tokenState } from "./tokens";

const now = new Date(2026, 11, 11, 12);
const inDays = (d: number) => timestampFromDate(new Date(now.getTime() + d * 86_400_000));

describe("tokens", () => {
  it("classifies tokens", () => {
    expect(tokenState({ expiresAt: inDays(30) }, now)).toBe("active");
    expect(tokenState({ expiresAt: inDays(3) }, now)).toBe("expiring");
    expect(tokenState({ expiresAt: inDays(-1) }, now)).toBe("expired");
    expect(tokenState({ expiresAt: inDays(30), revokedAt: inDays(-2) }, now)).toBe("revoked");
    expect(tokenState({}, now)).toBe("active");
  });
  it("puts usable tokens first, soonest to expire first", () => {
    const ts = [
      { id: "old", expiresAt: inDays(-1) },
      { id: "long", expiresAt: inDays(90) },
      { id: "gone", expiresAt: inDays(90), revokedAt: inDays(-1) },
      { id: "soon", expiresAt: inDays(2) },
    ];
    expect(sortTokens(ts, now).map((t) => t.id)).toEqual(["soon", "long", "old", "gone"]);
  });
});
