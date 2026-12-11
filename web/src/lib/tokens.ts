/** Personal API token states, for the tokens page. */
import type { APIToken } from "@gen/auth_pb";
import { toDate } from "./format";

export type TokenState = "active" | "expiring" | "expired" | "revoked";

/** A token that ends within this many days is flagged as expiring. */
export const EXPIRING_DAYS = 7;
export const MAX_NAME = 64;
export const LIFETIMES = [7, 30, 90, 365] as const;
const DAY_MS = 86_400_000;

export function tokenState(t: Pick<APIToken, "expiresAt" | "revokedAt">, now: Date = new Date()): TokenState {
  if (t.revokedAt) return "revoked";
  const end = toDate(t.expiresAt);
  if (!end) return "active";
  const left = end.getTime() - now.getTime();
  if (left <= 0) return "expired";
  return left < EXPIRING_DAYS * DAY_MS ? "expiring" : "active";
}

/** usable tokens first (soonest to expire first), then expired and revoked ones. */
export function sortTokens<T extends Pick<APIToken, "expiresAt" | "revokedAt">>(ts: T[], now: Date = new Date()): T[] {
  const live = (t: T) => ["active", "expiring"].includes(tokenState(t, now));
  const end = (t: T) => toDate(t.expiresAt)?.getTime() ?? Infinity;
  return [...ts].sort((a, b) => Number(live(b)) - Number(live(a)) || end(a) - end(b));
}
