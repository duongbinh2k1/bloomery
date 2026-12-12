import { Code, ConnectError, createClient, type Client } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import type { DescService } from "@bufbuild/protobuf";
import { AdminService } from "@gen/admin_pb";
import { AuthService } from "@gen/auth_pb";
import { EvidenceService } from "@gen/evidence_pb";
import { MetricsService } from "@gen/metrics_pb";
import { ResourceService } from "@gen/resource_pb";
import { KnowledgeService } from "@gen/knowledge_pb";
import { InboxService, RunService } from "@gen/run_pb";

// The browser authenticates with the session cookie; JSON requests satisfy
// the server's same-origin check (ADR 0021).
const transport = createConnectTransport({
  baseUrl: window.location.origin,
  useBinaryFormat: false,
  fetch: (input, init) => fetch(input, { ...init, credentials: "same-origin" }),
});

function client<T extends DescService>(svc: T): Client<T> {
  return createClient(svc, transport);
}

export const api = {
  auth: client(AuthService),
  runs: client(RunService),
  inbox: client(InboxService),
  evidence: client(EvidenceService),
  admin: client(AdminService),
  resources: client(ResourceService),
  metrics: client(MetricsService),
  knowledge: client(KnowledgeService),
};

/** Headers for a state-changing call: one key per user action. */
export function idem(key: string = crypto.randomUUID()) {
  return { headers: { "Idempotency-Key": key } };
}

export function isUnauthenticated(err: unknown): boolean {
  return err instanceof ConnectError && err.code === Code.Unauthenticated;
}

/** A short message for people; details stay in the console. */
export function errorText(err: unknown): string {
  if (err instanceof ConnectError) {
    return err.rawMessage || Code[err.code];
  }
  if (err instanceof Error) {
    return err.message;
  }
  return String(err);
}

export interface AuthConfig {
  oidc: boolean;
  tokenLogin: boolean;
}

export async function authConfig(): Promise<AuthConfig> {
  const res = await fetch("/auth/config", { credentials: "same-origin" });
  if (!res.ok) {
    return { oidc: false, tokenLogin: false };
  }
  return (await res.json()) as AuthConfig;
}

export async function tokenLogin(token: string): Promise<void> {
  const res = await fetch("/auth/token", {
    method: "POST",
    credentials: "same-origin",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ token }),
  });
  if (!res.ok) {
    throw new Error(res.status === 401 || res.status === 403 ? "That token was not accepted." : `Sign-in failed (${res.status}).`);
  }
}

export async function logout(): Promise<void> {
  await fetch("/auth/logout", { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json" } });
}
