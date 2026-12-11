import type { SkillReview } from "@gen/resource_pb";
import type { Tone } from "./status";

/** What a bundle's risk tier means (ADR 0025), with the chip tone to show it in. */
export function tier(t: number): { label: string; hint: string; tone: Tone } {
  switch (t) {
    case 0:
      return { label: "Tier 0", hint: "instructions only", tone: "ok" };
    case 1:
      return { label: "Tier 1", hint: "ships scripts", tone: "wait" };
    case 2:
      return { label: "Tier 2", hint: "reaches the network or MCP", tone: "bad" };
    default:
      return { label: "Unknown", hint: "bundle not pushed to this server", tone: "idle" };
  }
}

export function stateTone(state: string): Tone {
  return state === "pending" ? "wait" : state === "approved" || state === "auto-approved" ? "ok" : "idle";
}

/** Skills whose current bundle waits on the caller, riskiest first. */
export function waitingOnMe(skills: SkillReview[]): SkillReview[] {
  return skills.filter((s) => s.state === "pending" && s.canApprove).sort((a, b) => b.riskTier - a.riskTier || key(a).localeCompare(key(b)));
}

export function key(s: Pick<SkillReview, "scope" | "name">): string {
  return `${s.scope}/${s.name}`;
}

export function shortDigest(d: string): string {
  return d.replace(/^sha256:/, "").slice(0, 12);
}

export function bytes(n: number | bigint): string {
  const v = Number(n);
  if (v < 1024) return `${v} B`;
  if (v < 1024 * 1024) return `${(v / 1024).toFixed(1)} KB`;
  return `${(v / 1024 / 1024).toFixed(1)} MB`;
}

export function files(n: number): string {
  return n === 1 ? "1 file" : `${n} files`;
}
