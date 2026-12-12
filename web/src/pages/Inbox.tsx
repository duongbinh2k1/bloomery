import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useRef, useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import type { JsonObject } from "@bufbuild/protobuf";
import type { InboxItem } from "@gen/run_pb";
import type { SkillReview } from "@gen/resource_pb";
import { api, idem } from "../api";
import { ArtifactPicker } from "../components/ArtifactView";
import { SchemaForm } from "../components/SchemaForm";
import { SkillFiles } from "../components/SkillFiles";
import { Empty, ErrorNote, PageHead } from "../components/ui";
import { ago, shortId, usd, when } from "../lib/format";
import { lessonReach } from "../lib/lessons";
import { mcpKey, mcpTarget, mcpWaitingOnMe } from "../lib/mcp";
import { bytes, files, key as skillKey, shortDigest, tier, waitingOnMe } from "../lib/skills";
import { LessonItem } from "./InboxLesson";
import { McpItem } from "./InboxMcp";

const KIND: Record<string, [string, string]> = {
  approval: ["Approval", "wait"],
  form: ["Form", "info"],
  budget: ["Budget", "block"],
  protected_change: ["Protected files", "block"],
};

export function InboxPage() {
  const inbox = useQuery({ queryKey: ["inbox", ""], queryFn: () => api.inbox.listInbox({}), refetchInterval: 5_000 });
  const skillsQ = useQuery({ queryKey: ["skills"], queryFn: () => api.resources.listSkills({}), refetchInterval: 15_000 });
  const mcpQ = useQuery({ queryKey: ["mcp-servers"], queryFn: () => api.resources.listMcpServers({}), refetchInterval: 15_000 });
  const lessonsQ = useQuery({ queryKey: ["lessons"], queryFn: () => api.knowledge.listLessons({ state: "pending" }), refetchInterval: 15_000 });
  const items = inbox.data?.items ?? [];
  const skills = waitingOnMe(skillsQ.data?.skills ?? []);
  const servers = mcpWaitingOnMe(mcpQ.data?.servers ?? []);
  const lessons = (lessonsQ.data?.lessons ?? []).filter((l) => l.canDecide);
  const [params, setParams] = useSearchParams();
  const wanted = params.get("item");
  // An explicitly picked item wins; otherwise run decisions, then skills, then MCP servers.
  const wantedSkill = skills.find((s) => `skill:${skillKey(s)}` === wanted);
  const wantedServer = servers.find((s) => `mcp:${mcpKey(s)}` === wanted);
  const wantedLesson = lessons.find((l) => `lesson:${l.id}` === wanted);
  const wantedRun = items.find((it) => it.nodeId === wanted);
  const explicit = wantedRun ?? wantedSkill ?? wantedServer ?? wantedLesson;
  const picked = explicit ? wantedRun : items[0];
  const shownSkill = explicit ? wantedSkill : picked ? undefined : skills[0];
  const shownServer = explicit ? wantedServer : picked || shownSkill ? undefined : servers[0];
  const shownLesson = explicit ? wantedLesson : picked || shownSkill || shownServer ? undefined : lessons[0];
  const empty =
    inbox.isSuccess && skillsQ.isSuccess && mcpQ.isSuccess && lessonsQ.isSuccess && items.length + skills.length + servers.length + lessons.length === 0;
  return (
    <>
      <PageHead eyebrow="Waiting on you" title="Inbox" />
      <p className="note" style={{ marginTop: "calc(-1 * var(--space-4))", marginBottom: "var(--space-5)" }}>
        Only decisions you may take are listed: job role, separation of duties and project ownership are checked here and again by the server.
      </p>
      <ErrorNote error={inbox.error ?? skillsQ.error ?? mcpQ.error ?? lessonsQ.error} />
      {empty && <Empty>Nothing is waiting on you.</Empty>}
      {(picked || shownSkill || shownServer || shownLesson) && (
        <div className="inbox">
          <nav className="queue" aria-label="Waiting items">
            {items.map((it) => {
              const [text, t] = KIND[it.kind] ?? [it.kind, "idle"];
              return (
                <button key={it.nodeId} className="queue-item" aria-current={it.nodeId === picked?.nodeId} onClick={() => setParams({ item: it.nodeId }, { replace: true })}>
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
            {skills.map((s) => {
              const k = skillKey(s);
              const t = tier(s.riskTier);
              return (
                <button key={k} className="queue-item" aria-current={k === (shownSkill && skillKey(shownSkill))} onClick={() => setParams({ item: `skill:${k}` }, { replace: true })}>
                  <span className="queue-top">
                    <span style={{ display: "flex", gap: "var(--space-2)", alignItems: "center" }}>
                      <span className="chip info">Skill</span>
                      <span className={`chip ${t.tone}`}>{t.label}</span>
                    </span>
                    {s.pushedAt && <span className="note">{ago(s.pushedAt).replace(" ago", "")}</span>}
                  </span>
                  <span className="queue-title">Review skill {s.name}</span>
                  <span className="note">
                    {s.scope} · <span className="mono">{shortDigest(s.digest)}</span>
                  </span>
                </button>
              );
            })}
            {servers.map((s) => {
              const k = mcpKey(s);
              return (
                <button key={`mcp:${k}`} className="queue-item" aria-current={k === (shownServer && mcpKey(shownServer))} onClick={() => setParams({ item: `mcp:${k}` }, { replace: true })}>
                  <span className="queue-top">
                    <span style={{ display: "flex", gap: "var(--space-2)", alignItems: "center" }}>
                      <span className="chip info">MCP server</span>
                      <span className="chip bad">Network</span>
                    </span>
                    {s.updatedAt && <span className="note">{ago(s.updatedAt).replace(" ago", "")}</span>}
                  </span>
                  <span className="queue-title">Review MCP server {s.name}</span>
                  <span className="note">
                    {s.scope} · <span className="mono">{mcpTarget(s)}</span>
                  </span>
                </button>
              );
            })}
            {lessons.map((l) => (
              <button key={`lesson:${l.id}`} className="queue-item" aria-current={l.id === shownLesson?.id} onClick={() => setParams({ item: `lesson:${l.id}` }, { replace: true })}>
                <span className="queue-top">
                  <span className="chip info">Lesson</span>
                  <span className="note">{ago(l.createdAt).replace(" ago", "")}</span>
                </span>
                <span className="queue-title">{l.title}</span>
                <span className="note">
                  {lessonReach(l.scope)} · from {l.project}
                </span>
              </button>
            ))}
          </nav>
          {picked ? (
            <Item key={picked.nodeId} item={picked} />
          ) : shownSkill ? (
            <SkillItem key={skillKey(shownSkill)} skill={shownSkill} />
          ) : shownServer ? (
            <McpItem key={mcpKey(shownServer)} server={shownServer} />
          ) : (
            shownLesson && <LessonItem key={shownLesson.id} lesson={shownLesson} />
          )}
        </div>
      )}
    </>
  );
}

function SkillItem({ skill: s }: { skill: SkillReview }) {
  const qc = useQueryClient();
  const key = useRef(crypto.randomUUID());
  const approve = useMutation({
    mutationFn: () => api.resources.approveSkill({ scope: s.scope, name: s.name }, idem(key.current)),
    onSuccess: () => {
      key.current = crypto.randomUUID();
      void qc.invalidateQueries({ queryKey: ["skills"] });
    },
  });
  const t = tier(s.riskTier);
  const id = `skill-${skillKey(s)}`;
  return (
    <article className="panel decision" aria-labelledby={id}>
      <div className="stack" style={{ gap: "var(--space-4)" }}>
        <div className="panel-head" style={{ marginBottom: 0 }}>
          <h2 id={id}>Review skill {s.name}</h2>
          <span className={`chip ${t.tone}`}>{t.label}</span>
          <Link className="aside" to="/skills?show=mine">
            All skills →
          </Link>
        </div>
        {s.description && <p>{s.description}</p>}
        <dl className="tiles">
          <div>
            <dt>Risk</dt>
            <dd>{t.hint}</dd>
          </div>
          <div>
            <dt>Scope</dt>
            <dd className="mono">{s.scope}</dd>
          </div>
          <div>
            <dt>Version</dt>
            <dd className="mono">{s.version || "—"}</dd>
          </div>
          <div>
            <dt>Bundle</dt>
            <dd>
              <span className="mono" title={s.digest}>
                {shortDigest(s.digest)}
              </span>{" "}
              · {files(s.files)} · {bytes(s.sizeBytes)}
            </dd>
          </div>
          <div>
            <dt>Pushed</dt>
            <dd title={when(s.pushedAt)}>
              {s.pushedBy} · {ago(s.pushedAt)}
            </dd>
          </div>
          <div>
            <dt>Who may approve</dt>
            <dd>{s.owners.length ? s.owners.join(", ") : "admins of the scope"}</dd>
          </div>
        </dl>
        <section aria-label="Bundle files" className="stack" style={{ gap: "var(--space-3)" }}>
          <h3 style={{ margin: 0, fontSize: "var(--text-sm)", color: "var(--muted)", fontWeight: 500 }}>What you approve</h3>
          <SkillFiles scope={s.scope} name={s.name} digest={s.digest} />
        </section>
        <p className="note">Runs pin this exact digest; a new version needs a new review.</p>
        <ErrorNote error={approve.error} />
        <div className="row">
          <button className="btn primary" onClick={() => approve.mutate()} disabled={approve.isPending}>
            Approve this version
          </button>
          <span className="note" style={{ marginLeft: "auto" }}>
            You did not write or push it · recorded in the audit log
          </span>
        </div>
      </div>
    </article>
  );
}

function title(it: InboxItem): string {
  if (it.kind === "budget") return `${it.nodeKey} hit its budget`;
  if (it.kind === "form") return `Fill in ${it.nodeKey}`;
  if (it.kind === "protected_change") return `Review ${it.nodeKey}'s change to protected files`;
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
          {item.kind === "protected_change" ? (
            <>
              <div>
                <dt>Changed</dt>
                <dd className="mono">{item.files.join(", ")}</dd>
              </div>
              <div>
                <dt>Still to approve</dt>
                <dd>{item.missingRoles.map((r) => `job role ${r}`).join(", ")}</dd>
              </div>
            </>
          ) : item.kind === "budget" ? (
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
        {item.kind !== "budget" && <ArtifactPicker runId={item.runId} artifacts={item.artifacts} />}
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
        {item.kind === "protected_change" && (
          <p className="note">
            The agent changed files that policy protects, such as lint rules or tests. Read the diff (artifact{" "}
            <span className="mono">protected-changes</span> above) before approving: each listed role approves once, and a
            rejection fails the run.
          </p>
        )}
        {(item.kind === "approval" || item.kind === "form" || item.kind === "protected_change") && (
          <div className="row">
            {item.kind !== "form" && (
              <label className="field" style={{ flex: "1 1 100%" }}>
                <span>
                  Comment{" "}
                  <span className="hint">
                    {item.kind === "protected_change"
                      ? "required to reject; it says why the run fails"
                      : "required to reject; it goes back to the node that redoes the work"}
                  </span>
                </span>
                <textarea rows={3} value={comment} onChange={(e) => setComment(e.target.value)} placeholder="What should change?" />
              </label>
            )}
            {item.kind !== "form" && (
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
