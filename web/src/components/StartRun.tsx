import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo, useRef, useState, type KeyboardEvent } from "react";
import type { JsonObject } from "@bufbuild/protobuf";
import { api, idem } from "../api";
import { approvals, inputsSchema, plan } from "../lib/workflow";
import { fields } from "../lib/schemaForm";
import { CloseIcon, PlayIcon } from "./icons";
import { SchemaForm } from "./SchemaForm";
import { ErrorNote } from "./ui";

const FORM_ID = "start-run-form";

interface Props {
  projects: string[];
  defaultProject: string;
  onClose: () => void;
  onStarted: (runId: string) => void;
}

/** StartRunDialog picks a project and workflow, fills its inputs and starts a run. */
export function StartRunDialog({ projects, defaultProject, onClose, onStarted }: Props) {
  const ref = useRef<HTMLDialogElement>(null);
  const qc = useQueryClient();
  const [project, setProject] = useState(defaultProject || projects[0] || "");
  const [workflow, setWorkflow] = useState("");
  const key = useRef(crypto.randomUUID());

  useEffect(() => {
    const d = ref.current;
    if (d && !d.open) d.showModal();
  }, []);
  useEffect(() => {
    if (!project && projects.length) setProject(projects[0]);
  }, [project, projects]);

  const workflows = useQuery({ queryKey: ["resources", "Workflow"], queryFn: () => api.resources.list({ kind: "Workflow", pageSize: 500 }) });
  const choices = useMemo(
    () =>
      (workflows.data?.resources ?? [])
        .filter((w) => !w.metadata?.scope.startsWith("project/") || w.metadata.scope === `project/${project}`)
        .sort((a, b) => (a.metadata?.name ?? "").localeCompare(b.metadata?.name ?? "")),
    [workflows.data, project],
  );
  const chosen = choices.find((w) => w.metadata?.name === workflow) ?? choices[0];
  const name = chosen?.metadata?.name ?? "";
  const spec = chosen?.spec as Record<string, unknown> | undefined;
  const steps = useMemo(() => plan(spec), [spec]);
  const schema = useMemo(() => inputsSchema(spec), [spec]);
  const inputNames = fields(schema).map((f) => f.name);

  const start = useMutation({
    mutationFn: (inputs: Record<string, unknown>) => api.runs.startRun({ project, workflow: name, inputs: inputs as JsonObject }, idem(key.current)),
    onSuccess: (res) => {
      key.current = crypto.randomUUID();
      void qc.invalidateQueries({ queryKey: ["runs"] });
      if (res.run) onStarted(res.run.id);
    },
  });

  const onKey = (e: KeyboardEvent) => {
    if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
      e.preventDefault();
      (document.getElementById(FORM_ID) as HTMLFormElement | null)?.requestSubmit();
    }
  };

  return (
    <dialog ref={ref} className="sheet" aria-labelledby="start-title" onClose={onClose} onKeyDown={onKey}>
      <div className="sheet-main">
        <header className="sheet-head">
          <div>
            <h2 id="start-title">Start a run</h2>
            <p className="note">
              Also from anywhere with <span className="kbd">⌘K</span>
            </p>
          </div>
          <button className="btn icon ghost" onClick={() => ref.current?.close()} aria-label="Close">
            <CloseIcon />
          </button>
        </header>

        <label className="field">
          Project
          <select value={project} onChange={(e) => setProject(e.target.value)} required>
            {projects.map((p) => (
              <option key={p}>{p}</option>
            ))}
          </select>
        </label>

        <fieldset className="choices">
          <legend>Workflow</legend>
          {choices.length === 0 && <p className="note">No workflow can run in {project || "this project"} yet. Apply one with bloomery apply -f.</p>}
          <div className="choice-grid">
            {choices.map((w) => {
              const n = w.metadata?.name ?? "";
              const s = w.spec as Record<string, unknown> | undefined;
              const st = plan(s);
              const ap = approvals(st, s);
              return (
                <label key={n} className="choice">
                  <input type="radio" name="workflow" value={n} checked={n === name} onChange={() => setWorkflow(n)} />
                  <b>{n}</b>
                  <span className="mono">
                    {st.length} nodes{ap ? ` · ${ap} approval${ap === 1 ? "" : "s"}` : ""}
                  </span>
                </label>
              );
            })}
          </div>
        </fieldset>

        {chosen && (
          <div className="stack">
            <SchemaForm key={`${project}/${name}`} id={FORM_ID} schema={schema} busy={start.isPending} onSubmit={(v) => start.mutate(v)} />
            {inputNames.length === 0 && <p className="note">This workflow takes no inputs.</p>}
          </div>
        )}
        <ErrorNote error={start.error} />

        <footer className="sheet-foot">
          <button className="btn primary" type="submit" form={FORM_ID} disabled={!project || !name || start.isPending}>
            <PlayIcon /> {start.isPending ? "Starting…" : "Start run"}
          </button>
          <button className="btn" type="button" onClick={() => ref.current?.close()}>
            Cancel
          </button>
          <span className="note" style={{ marginLeft: "auto" }}>
            <span className="kbd">⌘ ↵</span> to start
          </span>
        </footer>
      </div>

      <aside className="sheet-side" aria-label="What will happen">
        <h3>What will happen</h3>
        <ol className="plan">
          {steps.map((s, i) => (
            <li key={s.key} className={i === 0 ? "first" : undefined}>
              <span className="plan-key">
                <b className="mono">{s.key}</b> <span className="note">{s.type}</span>
              </span>
              {s.detail && <span className="note">{s.detail}</span>}
            </li>
          ))}
        </ol>
        {name && (
          <div className="stack" style={{ gap: "var(--space-2)" }}>
            <span className="hint">Same run from the CLI</span>
            <pre className="doc">
              {[`bloomery run start --project ${project} --workflow ${name}`, ...inputNames.map((n) => `  --input ${n}=…`), "  --watch"].join(" \\\n")}
            </pre>
          </div>
        )}
      </aside>
    </dialog>
  );
}
