import { useMutation, useQuery } from "@tanstack/react-query";
import { useEffect, useRef, useState, type FormEvent } from "react";
import type { JsonObject } from "@bufbuild/protobuf";
import type { NodeInstance, TaskLogLine } from "@gen/run_pb";
import { api, errorText, idem } from "../api";
import { Chip, Empty, ErrorNote } from "../components/ui";
import { shortId, span, usd, when } from "../lib/format";

export function TasksTab({ runId, nodes, live }: { runId: string; nodes: NodeInstance[]; live: boolean }) {
  const tasks = useQuery({ queryKey: ["tasks", runId], queryFn: () => api.runs.listTasks({ runId }), refetchInterval: live ? 3_000 : false });
  const [picked, setPicked] = useState<string>();
  const list = tasks.data?.tasks ?? [];
  const current = picked ?? list[list.length - 1]?.id;
  const nodeKey = (id: string) => {
    const n = nodes.find((x) => x.id === id);
    return n ? `${n.key}${n.itemIndex !== undefined ? `[${n.itemIndex}]` : ""}${n.visit > 1 ? ` v${n.visit}` : ""}` : shortId(id);
  };
  const task = list.find((t) => t.id === current);
  if (tasks.isSuccess && list.length === 0) return <Empty>No tasks: this run has only server-side nodes so far.</Empty>;
  return (
    <div className="stack">
      <ErrorNote error={tasks.error} />
      <table className="ledger">
        <thead>
          <tr>
            <th>Task</th>
            <th>Node</th>
            <th>Kind</th>
            <th>Status</th>
            <th className="num">Attempt</th>
            <th className="num">Took</th>
            <th className="num">Cost</th>
            <th>Commit</th>
          </tr>
        </thead>
        <tbody>
          {list.map((t) => (
            <tr key={t.id} className={`link${t.id === current ? " selected" : ""}`} onClick={() => setPicked(t.id)}>
              <td className="mono">{shortId(t.id)}</td>
              <td className="mono">{nodeKey(t.nodeId)}</td>
              <td>{t.kind}</td>
              <td>
                <Chip status={t.status} />
                {t.error && <div className="note">{t.error.message}</div>}
              </td>
              <td className="num">{t.attempt}</td>
              <td className="num">{span(t.startedAt, t.finishedAt)}</td>
              <td className="num">{t.costUsd ? usd(t.costUsd) : "—"}</td>
              <td className="mono">{t.commit ? t.commit.slice(0, 10) : "—"}</td>
            </tr>
          ))}
        </tbody>
      </table>
      {task && <Logs runId={runId} taskId={task.id} live={!["succeeded", "failed", "canceled"].includes(task.status)} />}
    </div>
  );
}

/** Logs pages through GetTaskLogs and keeps following a running task. */
function Logs({ runId, taskId, live }: { runId: string; taskId: string; live: boolean }) {
  const [lines, setLines] = useState<TaskLogLine[]>([]);
  const [error, setError] = useState<unknown>();
  const after = useRef(0n);
  const box = useRef<HTMLPreElement>(null);
  useEffect(() => {
    setLines([]);
    after.current = 0n;
    let stop = false;
    let timer: ReturnType<typeof setTimeout>;
    const pull = async () => {
      try {
        for (;;) {
          const res = await api.runs.getTaskLogs({ runId, taskId, afterSeq: after.current, limit: 1000 });
          if (stop) return;
          if (res.chunks.length > 0) {
            after.current = res.chunks[res.chunks.length - 1].seq;
            setLines((l) => [...l, ...res.chunks]);
          }
          if (res.chunks.length < 1000) break;
        }
        setError(undefined);
      } catch (err) {
        setError(err);
      }
      if (live && !stop) timer = setTimeout(() => void pull(), 2_000);
    };
    void pull();
    return () => {
      stop = true;
      clearTimeout(timer);
    };
  }, [runId, taskId, live]);
  useEffect(() => {
    const el = box.current;
    if (el && el.scrollHeight - el.scrollTop - el.clientHeight < 80) el.scrollTop = el.scrollHeight;
  }, [lines]);
  return (
    <div className="stack">
      <h3>
        Log <small className="note mono">{shortId(taskId)}</small>
      </h3>
      <ErrorNote error={error} />
      <pre className="log" ref={box} aria-live="polite">
        {lines.length === 0 ? <span className="system">{live ? "waiting for output…" : "no output"}</span> : lines.map((l) => (
          <span key={l.seq.toString()} className={l.stream}>
            {l.data}
          </span>
        ))}
      </pre>
    </div>
  );
}

const TEXT = /^(text\/|application\/(json|yaml|x-yaml|xml|toml))|markdown/;

export function ArtifactsTab({ runId }: { runId: string }) {
  const arts = useQuery({ queryKey: ["artifacts", runId], queryFn: () => api.runs.listArtifacts({ runId }) });
  const [open, setOpen] = useState<string>();
  const content = useQuery({
    queryKey: ["artifact", runId, open],
    queryFn: () => api.runs.getArtifact({ runId, id: open! }),
    enabled: !!open,
  });
  const list = arts.data?.artifacts ?? [];
  if (arts.isSuccess && list.length === 0) return <Empty>No artifacts yet.</Empty>;
  const shown = content.data?.artifact;
  return (
    <div className="stack">
      <ErrorNote error={arts.error} />
      <table className="ledger">
        <thead>
          <tr>
            <th>Name</th>
            <th>Node</th>
            <th>Path</th>
            <th>Type</th>
            <th className="num">Size</th>
            <th>sha256</th>
          </tr>
        </thead>
        <tbody>
          {list.map((a) => (
            <tr key={a.id} className={`link${a.id === open ? " selected" : ""}`} onClick={() => setOpen(a.id === open ? undefined : a.id)}>
              <td>{a.name}</td>
              <td className="mono">
                {a.nodeKey}
                {a.itemIndex !== undefined ? `[${a.itemIndex}]` : ""}
              </td>
              <td className="mono">{a.path}</td>
              <td>{a.mediaType}</td>
              <td className="num">{a.size.toString()}</td>
              <td className="mono">{a.sha256.slice(0, 12)}</td>
            </tr>
          ))}
        </tbody>
      </table>
      <ErrorNote error={content.error} />
      {shown && content.data && (
        <div className="stack">
          <h3>{shown.path}</h3>
          {TEXT.test(shown.mediaType) ? (
            <pre className="doc">{new TextDecoder().decode(content.data.content)}</pre>
          ) : (
            <p className="note">Binary content ({shown.size.toString()} bytes, {shown.mediaType}).</p>
          )}
        </div>
      )}
    </div>
  );
}

interface Statement {
  subject?: { name: string; digest: Record<string, string> }[];
  predicateType?: string;
  predicate?: unknown;
}

function decodeStatement(envelope: Uint8Array): Statement | undefined {
  try {
    const env = JSON.parse(new TextDecoder().decode(envelope)) as { payload: string };
    return JSON.parse(atob(env.payload)) as Statement;
  } catch {
    return undefined;
  }
}

export function EvidenceTab({ runId, done }: { runId: string; done: boolean }) {
  const atts = useQuery({ queryKey: ["attestations", runId], queryFn: () => api.evidence.getAttestations({ runId }) });
  const verify = useMutation({ mutationFn: () => api.evidence.verifyRun({ runId }) });
  const exportBundle = useMutation({
    mutationFn: () => api.evidence.exportBundle({ runId }),
    onSuccess: (res) => {
      const url = URL.createObjectURL(new Blob([res.bundle.slice()], { type: "application/json" }));
      const a = document.createElement("a");
      a.href = url;
      a.download = `bloomery-evidence-${runId}.json`;
      a.click();
      URL.revokeObjectURL(url);
    },
  });
  const [open, setOpen] = useState<number>();
  const list = atts.data?.attestations ?? [];
  const report = verify.data ? (JSON.parse(new TextDecoder().decode(verify.data.report)) as unknown) : undefined;
  return (
    <div className="stack">
      <div className="row">
        <button className="btn primary" onClick={() => verify.mutate()} disabled={verify.isPending || list.length === 0}>
          Verify evidence
        </button>
        <button className="btn" onClick={() => exportBundle.mutate()} disabled={exportBundle.isPending || list.length === 0}>
          Export bundle
        </button>
        {!done && <span className="note">The run attestation is signed when the run ends.</span>}
      </div>
      <ErrorNote error={atts.error ?? verify.error ?? exportBundle.error} />
      {verify.data && (
        <div className={verify.data.valid ? "panel" : "error"}>
          <strong>{verify.data.valid ? "✓ Evidence verified" : "✗ Evidence did not verify"}</strong>
          <details>
            <summary className="note">Report</summary>
            <pre className="doc">{JSON.stringify(report, null, 2)}</pre>
          </details>
        </div>
      )}
      {atts.isSuccess && list.length === 0 ? (
        <Empty>No attestations yet.</Empty>
      ) : (
        <table className="ledger">
          <thead>
            <tr>
              <th>Kind</th>
              <th>Subject</th>
              <th>Predicate</th>
            </tr>
          </thead>
          <tbody>
            {list.map((a, i) => {
              const st = open === i ? decodeStatement(a.envelope) : undefined;
              return (
                <tr key={i} className={`link${open === i ? " selected" : ""}`} onClick={() => setOpen(open === i ? undefined : i)}>
                  <td>{a.kind}</td>
                  <td className="mono">
                    {a.kind === "task" ? shortId(a.id) : a.id}
                    {st && <pre className="doc">{JSON.stringify(st, null, 2)}</pre>}
                  </td>
                  <td className="mono">{a.predicateType}</td>
                </tr>
              );
            })}
          </tbody>
        </table>
      )}
    </div>
  );
}

export function SignalTab({ runId, nodes, done }: { runId: string; nodes: NodeInstance[]; done: boolean }) {
  const waiting = nodes.filter((n) => n.status === "waiting_signal");
  const [name, setName] = useState("");
  const [payload, setPayload] = useState("{}");
  const [bad, setBad] = useState("");
  const key = useRef(crypto.randomUUID());
  const send = useMutation({
    mutationFn: (p: JsonObject) => api.runs.sendSignal({ runId, name, payload: p }, idem(key.current)),
    onSuccess: () => {
      key.current = crypto.randomUUID();
    },
  });
  const submit = (e: FormEvent) => {
    e.preventDefault();
    try {
      const p = JSON.parse(payload || "{}") as unknown;
      if (typeof p !== "object" || p === null || Array.isArray(p)) throw new Error("payload must be a JSON object");
      setBad("");
      send.mutate(p as JsonObject);
    } catch (err) {
      setBad(errorText(err));
    }
  };
  if (done) return <Empty>The run has ended; it takes no more signals.</Empty>;
  return (
    <form className="panel stack" onSubmit={submit}>
      <p className="note">
        {waiting.length > 0 ? (
          <>
            Waiting for a signal: <span className="mono">{waiting.map((n) => n.key).join(", ")}</span> (since {when(waiting[0].startedAt ?? waiting[0].readyAt)}).
          </>
        ) : (
          "No node is waiting for a signal right now; a signal sent now is kept for the next wait node that matches it."
        )}
      </p>
      <div className="row">
        <label className="field">
          Signal name
          <input value={name} onChange={(e) => setName(e.target.value)} placeholder="ci.pipeline.succeeded" required />
        </label>
      </div>
      <label className="field">
        Payload (JSON)
        <textarea className="code" rows={3} value={payload} onChange={(e) => setPayload(e.target.value)} spellCheck={false} />
      </label>
      {bad && <div className="error">{bad}</div>}
      <ErrorNote error={send.error} />
      {send.data && <p className="note">Sent (signal {shortId(send.data.signalId)}).</p>}
      <div>
        <button className="btn primary" disabled={!name || send.isPending}>
          Send signal
        </button>
      </div>
    </form>
  );
}
