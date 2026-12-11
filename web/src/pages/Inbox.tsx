import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useRef, useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import type { JsonObject } from "@bufbuild/protobuf";
import type { InboxItem } from "@gen/run_pb";
import { api, idem } from "../api";
import { SchemaForm } from "../components/SchemaForm";
import { Empty, ErrorNote, PageHead } from "../components/ui";
import { ago, shortId, usd } from "../lib/format";

const KIND: Record<string, [string, string]> = {
  approval: ["Approval", "wait"],
  form: ["Form", "info"],
  budget: ["Budget", "block"],
};

export function InboxPage() {
  const inbox = useQuery({ queryKey: ["inbox", ""], queryFn: () => api.inbox.listInbox({}), refetchInterval: 5_000 });
  const items = inbox.data?.items ?? [];
  const [params, setParams] = useSearchParams();
  const picked = items.find((it) => it.nodeId === params.get("item")) ?? items[0];
  return (
    <>
      <PageHead eyebrow="Waiting on you" title="Inbox" />
      <p className="note" style={{ marginTop: "calc(-1 * var(--space-4))", marginBottom: "var(--space-5)" }}>
        Only decisions you may take are listed: job role, separation of duties and project ownership are checked here and again by the server.
      </p>
      <ErrorNote error={inbox.error} />
      {inbox.isSuccess && items.length === 0 && <Empty>Nothing is waiting on you.</Empty>}
      {picked && (
        <div className="inbox">
          <nav className="queue" aria-label="Waiting items">
            {items.map((it) => {
              const [text, t] = KIND[it.kind] ?? [it.kind, "idle"];
              return (
                <button key={it.nodeId} className="queue-item" aria-current={it.nodeId === picked.nodeId} onClick={() => setParams({ item: it.nodeId }, { replace: true })}>
                  <span className="queue-top">
                    <span className={`chip ${t}`}>{text}</span>
                    <span className="note">{ago(it.waitingSince).replace(" ago", "")}</span>
                  </span>
                  <span className="queue-title">{title(it)}</span>
                  <span className="note">
                    {it.project} / {it.workflow} · <span className="mono">{shortId(it.runId)}</span>
                  </span>
                </button>
              );
            })}
          </nav>
          <Item key={picked.nodeId} item={picked} />
        </div>
      )}
    </>
  );
}

function title(it: InboxItem): string {
  if (it.kind === "budget") return `${it.nodeKey} hit its budget`;
  if (it.kind === "form") return `Fill in ${it.nodeKey}`;
  return `Approve ${it.nodeKey}`;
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
  const [kindText, kindTone] = KIND[item.kind] ?? [item.kind, "idle"];
  return (
    <article className="panel decision" aria-labelledby={`dec-${item.nodeId}`}>
      <div className="stack" style={{ gap: "var(--space-4)" }}>
        <div className="panel-head" style={{ marginBottom: 0 }}>
          <h2 id={`dec-${item.nodeId}`}>{title(item)}</h2>
          <span className={`chip ${kindTone}`}>{kindText}</span>
          {item.visit > 1 && <span className="note">visit {item.visit}</span>}
          <Link className="aside" to={`/runs/${item.runId}`}>
            Open run →
          </Link>
        </div>
        <dl className="tiles">
          <div>
            <dt>Run</dt>
            <dd>
              {item.project} / {item.workflow} · <span className="mono">{shortId(item.runId)}</span>
            </dd>
          </div>
          {item.kind === "budget" ? (
            <>
              <div>
                <dt>Why</dt>
                <dd>{item.reason || "budget exceeded"}</dd>
              </div>
              <div>
                <dt>Spent</dt>
                <dd className="mono">{usd(item.costUsd)}</dd>
              </div>
            </>
          ) : (
            <>
              <div>
                <dt>Who may decide</dt>
                <dd>{item.role ? `job role ${item.role}` : "any project member"}</dd>
              </div>
              <div>
                <dt>Approvals</dt>
                <dd className="mono">
                  {item.approvals} of {item.required}
                </dd>
              </div>
            </>
          )}
          <div>
            <dt>Waiting</dt>
            <dd>{ago(item.waitingSince).replace(" ago", "")}</dd>
          </div>
        </dl>
        {item.feedback && <div className="feedback">Earlier feedback: {item.feedback}</div>}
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
          <div className="panel sunk">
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
              <label className="field" style={{ flex: "1 1 100%" }}>
                <span>
                  Comment <span className="hint">required to reject; it goes back to the node that redoes the work</span>
                </span>
                <textarea rows={3} value={comment} onChange={(e) => setComment(e.target.value)} placeholder="What should change?" />
              </label>
            )}
            {item.kind === "approval" && (
              <button className="btn primary" onClick={() => approve.mutate()} disabled={busy}>
                Approve
              </button>
            )}
            <button className="btn" onClick={() => reject.mutate()} disabled={busy || !comment.trim()}>
              Reject with comment
            </button>
            <span className="note" style={{ marginLeft: "auto" }}>
              Recorded in the audit log
            </span>
          </div>
        )}
      </div>
    </article>
  );
}
