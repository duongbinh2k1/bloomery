import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useRef } from "react";
import type { McpServerReview } from "@gen/resource_pb";
import { api, idem } from "../api";
import { ErrorNote } from "../components/ui";
import { ago, when } from "../lib/format";
import { mcpKey, mcpTarget } from "../lib/mcp";
import { shortDigest } from "../lib/skills";

/** The Inbox panel for an McpServer whose current spec waits on the caller (ADR 0027). */
export function McpItem({ server: s }: { server: McpServerReview }) {
  const qc = useQueryClient();
  const key = useRef(crypto.randomUUID());
  const approve = useMutation({
    mutationFn: () => api.resources.approveMcpServer({ scope: s.scope, name: s.name }, idem(key.current)),
    onSuccess: () => {
      key.current = crypto.randomUUID();
      void qc.invalidateQueries({ queryKey: ["mcp-servers"] });
    },
  });
  const id = `mcp-${mcpKey(s)}`;
  return (
    <article className="panel decision" aria-labelledby={id}>
      <div className="stack" style={{ gap: "var(--space-4)" }}>
        <div className="panel-head" style={{ marginBottom: 0 }}>
          <h2 id={id}>Review MCP server {s.name}</h2>
          <span className="chip bad">Network</span>
        </div>
        {s.description && <p>{s.description}</p>}
        <dl className="tiles">
          <div>
            <dt>{s.transport === "stdio" ? "Command" : "URL"}</dt>
            <dd className="mono" style={{ wordBreak: "break-all" }}>
              {mcpTarget(s)}
            </dd>
          </div>
          <div>
            <dt>Scope</dt>
            <dd className="mono">{s.scope}</dd>
          </div>
          <div>
            <dt>Spec</dt>
            <dd className="mono" title={s.digest}>
              {shortDigest(s.digest)}
            </dd>
          </div>
          <div>
            <dt>Changed</dt>
            <dd title={when(s.updatedAt)}>
              {s.author} · {ago(s.updatedAt)}
            </dd>
          </div>
          <div>
            <dt>Who may approve</dt>
            <dd>{s.owners.length ? s.owners.join(", ") : "admins of the scope"}</dd>
          </div>
        </dl>
        <section aria-label="Tools" className="stack" style={{ gap: "var(--space-2)" }}>
          <h3 style={{ margin: 0, fontSize: "var(--text-sm)", color: "var(--muted)", fontWeight: 500 }}>Tools the agent may call</h3>
          {s.tools.length ? (
            <ul className="tool-pins">
              {s.tools.map((t) => (
                <li key={t} className="mono">
                  {t}
                </li>
              ))}
            </ul>
          ) : (
            <p className="warn-text">No tool pins: the agent may call any tool this server offers, and changes to its tools go unnoticed.</p>
          )}
        </section>
        <p className="note">Runs use the spec approved here; a new URL, command or set of pins needs a new review.</p>
        <ErrorNote error={approve.error} />
        <div className="row">
          <button className="btn primary" onClick={() => approve.mutate()} disabled={approve.isPending}>
            Approve this spec
          </button>
          <span className="note" style={{ marginLeft: "auto" }}>
            You did not write it · recorded in the audit log
          </span>
        </div>
      </div>
    </article>
  );
}
