import { useQuery } from "@tanstack/react-query";
import { useMemo, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { stringify } from "yaml";
import { api } from "../api";
import { SearchIcon } from "../components/icons";
import { ProjectSchedules } from "../components/ProjectSchedules";
import { Empty, ErrorNote, PageHead } from "../components/ui";
import { ago, when } from "../lib/format";
import { tokens } from "../lib/yamlTokens";

const KINDS = ["Workflow", "Policy", "Project", "Pack", "AgentProfile", "Skill", "SandboxTemplate", "DataPlan", "Unit", "Organization"];

/** A read-only view of applied resources; changes go through `bloomery apply`. */
export function ResourcesPage() {
  const [params, setParams] = useSearchParams();
  const kind = params.get("kind") ?? "Workflow";
  const picked = params.get("name") ?? "";
  const [q, setQ] = useState("");
  const list = useQuery({ queryKey: ["resources", kind], queryFn: () => api.resources.list({ kind, pageSize: 500 }) });
  const rows = useMemo(() => list.data?.resources ?? [], [list.data]);
  const shown = rows.filter((r) => !q.trim() || `${r.metadata?.name} ${r.metadata?.scope}`.toLowerCase().includes(q.trim().toLowerCase()));
  const idOf = (r: (typeof rows)[number]) => `${r.metadata?.scope}/${r.metadata?.name}`;
  const current = rows.find((r) => idOf(r) === picked) ?? shown[0];
  const yaml = current
    ? stringify({ apiVersion: current.apiVersion, kind: current.kind, metadata: { name: current.metadata?.name, scope: current.metadata?.scope, labels: current.metadata?.labels }, spec: current.spec })
    : "";

  return (
    <>
      <PageHead eyebrow={<>Read-only · change with <span className="mono">bloomery apply -f</span></>} title="Resources" />
      <div className="resources">
        <nav className="kinds" aria-label="Kinds">
          {KINDS.map((k) => (
            <button key={k} aria-current={k === kind} onClick={() => setParams(new URLSearchParams({ kind: k }), { replace: true })}>
              {k}
            </button>
          ))}
        </nav>

        <section className="res-list" aria-label={`${kind} resources`}>
          <label className="search">
            <SearchIcon size={14} />
            <input type="search" value={q} onChange={(e) => setQ(e.target.value)} placeholder={`Filter ${kind}`} aria-label={`Filter ${kind}`} />
          </label>
          <ErrorNote error={list.error} />
          {list.isSuccess && rows.length === 0 && <p className="note">No {kind} resources.</p>}
          {shown.map((r) => (
            <button key={idOf(r)} className="res" aria-current={current !== undefined && idOf(r) === idOf(current)} onClick={() => setParams(new URLSearchParams({ kind, name: idOf(r) }), { replace: true })}>
              <span className="strong">{r.metadata?.name}</span>
              <span className="note">
                <span className="mono">{r.metadata?.scope}</span> · gen <span className="mono">{r.status?.generation.toString()}</span>
              </span>
            </button>
          ))}
        </section>

        {current ? (
          <section className="panel flush res-detail" aria-label={`${kind} ${current.metadata?.name}`}>
            <div className="res-head">
              <h2>{current.metadata?.name}</h2>
              <span className="tag mono">
                {current.kind} · generation {current.status?.generation.toString()}
              </span>
              <span className="note" title={when(current.status?.updateTime)}>
                updated {ago(current.status?.updateTime)}
              </span>
            </div>
            {current.kind === "Project" && current.metadata?.name && <ProjectSchedules project={current.metadata.name} />}
            <pre className="code-view" aria-label="YAML">
              {yaml.replace(/\n$/, "").split("\n").map((line, i) => (
                <span key={i} className="code-line">
                  <span className="ln" aria-hidden="true">
                    {i + 1}
                  </span>
                  {tokens(line).map((t, j) => (
                    <span key={j} className={`t-${t.kind}`}>
                      {t.text}
                    </span>
                  ))}
                  {"\n"}
                </span>
              ))}
            </pre>
          </section>
        ) : (
          <Empty>Pick a resource to see its YAML.</Empty>
        )}
      </div>
    </>
  );
}
