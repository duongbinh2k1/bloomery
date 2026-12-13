/** The chip tone of a run, node or task status (DESIGN §7.2). */
export type Tone = "ok" | "bad" | "wait" | "block" | "live" | "idle";

const tones: Record<string, Tone> = {
  succeeded: "ok",
  failed: "bad",
  rejected: "bad",
  canceled: "idle",
  skipped: "idle",
  pending: "idle",
  queued: "idle",
  ready: "live",
  running: "live",
  leased: "live",
  waiting_approval: "wait",
  waiting_signal: "wait",
  blocked: "block",
};

export function tone(status: string): Tone {
  return tones[status] ?? "idle";
}

export function label(status: string): string {
  return status.replace(/_/g, " ");
}

export function terminal(status: string): boolean {
  return status === "succeeded" || status === "failed" || status === "canceled";
}

// runChip is how a run's status reads: a held run (ADR 0067) and a run
// being canceled show that instead of "running".
export function runChip(r: { status: string; cancelRequested: boolean; heldReason: string }): { status: string; text?: string } {
  if (terminal(r.status)) return { status: r.status };
  if (r.heldReason) return { status: "blocked", text: "held" };
  if (r.cancelRequested) return { status: "running", text: "canceling" };
  return { status: r.status };
}
