import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useRef, useState } from "react";
import { Link } from "react-router-dom";
import type { JsonObject } from "@bufbuild/protobuf";
import type { InboxItem } from "@gen/run_pb";
import { api, idem } from "../api";
import { SchemaForm } from "../components/SchemaForm";
import { Empty, ErrorNote, PageHead } from "../components/ui";
import { ago, shortId, usd } from "../lib/format";

export function InboxPage() {
  const inbox = useQuery({ queryKey: ["inbox", ""], queryFn: () => api.inbox.listInbox({}), refetchInterval: 5_000 });
  const items = inbox.data?.items ?? [];
  return (
    <>
      <PageHead eyebrow="Waiting on you" title="Inbox" />
      <p className="note" style={{ marginTop: "-1rem", marginBottom: "var(--space-6)" }}>
        Only decisions you may take are listed: your job role, separation of duties and project ownership are checked here and again by the server.
      </p>
      <ErrorNote error={inbox.error} />
      {inbox.isSuccess && items.length === 0 && <Empty>Nothing is waiting on you.</Empty>}
      {items.map((it) => (
        <Item key={`${it.nodeId}`} item={it} />
      ))}
    </>
  );
}

function Item({ item }: { item: InboxItem }) {
  const qc = useQueryClient();
  const [comment, setComment] = useState("");
  const [budget, setBudget] = useState("");
  const key = useRef(crypto.randomUUID());
  const done = () => {
    key.current = crypto.randomUUID();
    void qc.invalidateQueries({ queryKey: ["inbox"] });
    void qc.invalidateQueries({ queryKey: ["run", item.runId] });
  };
  const base = { runId: item.runId, nodeKey: item.nodeKey, comment };
  const approve = useMutation({ mutationFn: () => api.inbox.approve(base, idem(key.current)), onSuccess: done });
  const reject = useMutation({ mutationFn: () => api.inbox.reject(base, idem(key.current)), onSuccess: done });
  const submit = useMutation({
    mutationFn: (values: Record<string, unknown>) => api.inbox.submitForm({ ...base, values: values as JsonObject }, idem(key.current)),
    onSuccess: done,
  });
  const raise = useMutation({
    mutationFn: () => api.inbox.raiseBudget({ ...base, budgetUsd: Number(budget) }, idem(key.current)),
    onSuccess: done,
  });
  const busy = approve.isPending || reject.isPending || submit.isPending || raise.isPending;
  const glyph = item.kind === "budget" ? "$" : item.kind === "form" ? "✎" : "?";
  return (
    <article className="inbox-item">
      <div className={`inbox-glyph ${item.kind}`} aria-hidden="true">
        {glyph}
      </div>
      <div className="stack" style={{ gap: "var(--space-3)" }}>
        <div>
          <div className="eyebrow">
            {item.project} · {item.workflow} · <Link to={`/runs/${item.runId}`}>run {shortId(item.runId)}</Link> · waiting {ago(item.waitingSince).replace(" ago", "")}
          </div>
          <h3>
            {item.kind === "budget" ? "Budget exceeded at " : item.kind === "form" ? "Fill in " : "Approve "}
            <span className="mono">{item.nodeKey}</span>
            {item.visit > 1 && <span className="note"> (visit {item.visit})</span>}
          </h3>
          {item.kind === "approval" || item.kind === "form" ? (
            <p className="note">
              {item.role ? (
                <>
                  Needs job role <strong>{item.role}</strong>
                </>
              ) : (
                "Any project member may decide"
              )}{" "}
              · {item.approvals} of {item.required} approval{item.required === 1 ? "" : "s"}
            </p>
          ) : (
            <p className="note">
              {item.reason} · spent {usd(item.costUsd)}
            </p>
          )}
          {item.feedback && <div className="feedback">Earlier feedback: {item.feedback}</div>}
        </div>
        <ErrorNote error={approve.error ?? reject.error ?? submit.error ?? raise.error} />
        {item.kind === "budget" && (
          <form
            className="row"
            onSubmit={(e) => {
              e.preventDefault();
              raise.mutate();
            }}
          >
            <label className="field">
              New node ceiling (USD)
              <input type="number" min="0" step="0.01" value={budget} onChange={(e) => setBudget(e.target.value)} required />
            </label>
            <label className="field" style={{ flex: 1 }}>
              Comment
              <input value={comment} onChange={(e) => setComment(e.target.value)} />
            </label>
            <button className="btn ember" disabled={busy || !budget}>
              Raise budget
            </button>
          </form>
        )}
        {item.kind === "form" && item.form && (
          <div className="panel">
            <SchemaForm schema={item.form} onSubmit={(v) => submit.mutate(v)} busy={busy}>
              <label className="field">
                Comment
                <input value={comment} onChange={(e) => setComment(e.target.value)} />
              </label>
            </SchemaForm>
          </div>
        )}
        {(item.kind === "approval" || item.kind === "form") && (
          <div className="row">
            {item.kind === "approval" && (
              <label className="field" style={{ flex: 1, minWidth: "16rem" }}>
                Comment (required to reject; it goes back to the node that redoes the work)
                <input value={comment} onChange={(e) => setComment(e.target.value)} />
              </label>
            )}
            {item.kind === "approval" && (
              <button className="btn primary" onClick={() => approve.mutate()} disabled={busy}>
                Approve
              </button>
            )}
            <button className="btn danger" onClick={() => reject.mutate()} disabled={busy || !comment.trim()}>
              Reject
            </button>
          </div>
        )}
      </div>
    </article>
  );
}
