import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";
import { SkillReviewSchema } from "@gen/resource_pb";
import { bytes, files, shortDigest, tier, waitingOnMe } from "./skills";

const s = (name: string, state: string, canApprove: boolean, riskTier: number) =>
  create(SkillReviewSchema, { scope: "org", name, state, canApprove, riskTier });

describe("skills", () => {
  it("lists only pending skills the caller may approve, riskiest first", () => {
    const got = waitingOnMe([s("a", "pending", true, 0), s("b", "pending", false, 2), s("c", "approved", true, 2), s("d", "pending", true, 2)]);
    expect(got.map((x) => x.name)).toEqual(["d", "a"]);
  });
  it("names tiers and formats digests and sizes", () => {
    expect(tier(2).tone).toBe("bad");
    expect(tier(-1).label).toBe("Unknown");
    expect(shortDigest("sha256:0123456789abcdef")).toBe("0123456789ab");
    expect(bytes(512)).toBe("512 B");
    expect(bytes(2048n)).toBe("2.0 KB");
    expect(files(1)).toBe("1 file");
    expect(files(2)).toBe("2 files");
  });
});
