import type { McpServerReview } from "@gen/resource_pb";

/** McpServers whose current spec waits on the caller (ADR 0027), by scope and name. */
export function mcpWaitingOnMe(servers: McpServerReview[]): McpServerReview[] {
  return servers.filter((s) => s.state === "pending" && s.canApprove).sort((a, b) => mcpKey(a).localeCompare(mcpKey(b)));
}

export function mcpKey(s: Pick<McpServerReview, "scope" | "name">): string {
  return `${s.scope}/${s.name}`;
}

/** Where the runner reaches the server: its URL, or the command it starts. */
export function mcpTarget(s: Pick<McpServerReview, "transport" | "url" | "command">): string {
  return s.transport === "stdio" ? s.command.join(" ") : s.url;
}
