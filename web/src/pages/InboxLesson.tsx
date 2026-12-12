import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { Link } from "react-router-dom";
import type { Lesson } from "@gen/knowledge_pb";
import { api } from "../api";
import { ErrorNote } from "../components/ui";
import { ago, shortId, when } from "../lib/format";
import { lessonReach } from "../lib/lessons";
import { shortDigest } from "../lib/skills";

/** The Inbox panel for a lesson an agent proposed (ADR 0026 step D). */
export function LessonItem({ lesson: l }: { lesson: Lesson }) {
  const qc = useQueryClient();
  const [comment, setComment] = useState("");
  const done = () => void qc.invalidateQueries({ queryKey: ["lessons"] });
  // Deciding is idempotent on the server (the same decision twice changes nothing): no Idempotency-Key needed.
  const approve = useMutation({ mutationFn: () => api.knowledge.approveLesson({ id: l.id, comment }), onSuccess: done });
  const reject = useMutation({ mutationFn: () => api.knowledge.rejectLesson({ id: l.id, comment }), onSuccess: done });
  const busy = approve.isPending || reject.isPending;
  const id = `lesson-${l.id}`;
  return (
    <article className="panel decision" aria-labelledby={id}>
      <div className="stack" style={{ gap: "var(--space-4)" }}>
        <div className="panel-head" style={{ marginBottom: 0 }}>
          <h2 id={id}>{l.title}</h2>
          <span className="chip info">Lesson</span>
          <Link className="aside" to={`/runs/${l.runId}`}>
            Open run →
          </Link>
        </div>
        <dl className="tiles">
          <div>
            <dt>Applies to</dt>
            <dd>{lessonReach(l.scope)}</dd>
          </div>
          <div>
            <dt>From</dt>
            <dd>
              {l.project} / {l.nodeKey} · <span className="mono">{shortId(l.runId)}</span>
            </dd>
          </div>
          <div>
            <dt>Agent worked for</dt>
            <dd>{l.proposedBy}</dd>
          </div>
          <div>
            <dt>Proposed</dt>
            <dd title={when(l.createdAt)}>{ago(l.createdAt)}</dd>
          </div>
          <div>
            <dt>Content</dt>
            <dd className="mono" title={l.digest}>
              {shortDigest(l.digest)}
            </dd>
          </div>
        </dl>
        <section aria-label="Lesson text" className="stack" style={{ gap: "var(--space-2)" }}>
          <h3 style={{ margin: 0, fontSize: "var(--text-sm)", color: "var(--muted)", fontWeight: 500 }}>What agents will read</h3>
          {/* Written by an agent: shown as plain text, never rendered as HTML. */}
          <pre className="panel sunk" style={{ whiteSpace: "pre-wrap", margin: 0 }}>
            {l.body}
          </pre>
        </section>
        <ErrorNote error={approve.error ?? reject.error} />
        <div className="row">
          <label className="field" style={{ flex: "1 1 100%" }}>
            <span>
              Comment <span className="hint">optional; recorded with the decision</span>
            </span>
            <textarea rows={2} value={comment} onChange={(e) => setComment(e.target.value)} />
          </label>
          <button className="btn primary" onClick={() => approve.mutate()} disabled={busy}>
            Approve lesson
          </button>
          <button className="btn" onClick={() => reject.mutate()} disabled={busy}>
            Reject
          </button>
          <span className="note" style={{ marginLeft: "auto" }}>
            Approved lessons are served by the lessons sources of their scope · recorded in the audit log
          </span>
        </div>
      </div>
    </article>
  );
}
