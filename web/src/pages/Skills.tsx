import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Fragment, useState } from "react";
import { useSearchParams } from "react-router-dom";
import type { SkillReview } from "@gen/resource_pb";
import { api, idem } from "../api";
import { SkillFiles } from "../components/SkillFiles";
import { Empty, ErrorNote, PageHead, Tabs } from "../components/ui";
import { ago, when } from "../lib/format";
import { bytes, files, key, shortDigest, stateTone, tier, waitingOnMe } from "../lib/skills";

type Filter = "all" | "mine" | "pending" | "approved";

export function SkillsPage() {
  const skills = useQuery({ queryKey: ["skills"], queryFn: () => api.resources.listSkills({}), refetchInterval: 15_000 });
  const [params, setParams] = useSearchParams();
  const filter = (params.get("show") as Filter | null) ?? "all";
  const list = skills.data?.skills ?? [];
  const mine = waitingOnMe(list);
  const shown =
    filter === "mine" ? mine : filter === "pending" ? list.filter((s) => s.state === "pending") : filter === "approved" ? list.filter((s) => s.state !== "pending") : list;
  return (
    <>
      <PageHead eyebrow="Agent Skills registry" title="Skills" />
      <section className="stats" aria-label="Skills">
        <div className="stat">
          <span className="stat-label">Skills</span>
          <span className="stat-value">{list.length}</span>
        </div>
        <div className="stat">
          <span className="stat-label">
            <span className="dot wait" aria-hidden="true" />
            Waiting on you
          </span>
          <span className="stat-value">{mine.length}</span>
        </div>
        <div className="stat">
          <span className="stat-label">Pending review</span>
          <span className="stat-value">{list.filter((s) => s.state === "pending").length}</span>
        </div>
        <div className="stat">
          <span className="stat-label">
            <span className="dot bad" aria-hidden="true" />
            Tier 2 (network, MCP)
          </span>
          <span className="stat-value">{list.filter((s) => s.riskTier === 2).length}</span>
        </div>
      </section>
      <Tabs<Filter>
        tabs={[
          ["all", "All"],
          ["mine", `Waiting on you${mine.length ? ` · ${mine.length}` : ""}`],
          ["pending", "Pending"],
          ["approved", "Usable"],
        ]}
        value={filter}
        onChange={(f) => setParams(f === "all" ? {} : { show: f }, { replace: true })}
      />
      <ErrorNote error={skills.error} />
      {skills.isSuccess && shown.length === 0 ? (
        <Empty>{list.length === 0 ? "No skills yet. Publish one with the CLI below." : "Nothing matches this filter."}</Empty>
      ) : (
        <div className="table-wrap">
          <table className="ledger">
            <thead>
              <tr>
                <th scope="col">Skill</th>
                <th scope="col">Scope</th>
                <th scope="col">Risk</th>
                <th scope="col">Review</th>
                <th scope="col">Bundle</th>
                <th scope="col">Owners</th>
                <th scope="col" className="num">
                  <span className="sr-only">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {shown.map((s) => (
                <Row key={key(s)} skill={s} />
              ))}
            </tbody>
          </table>
        </div>
      )}
      <section className="panel join" aria-labelledby="publish-title">
        <div className="stack">
          <h2 id="publish-title">Publish a skill</h2>
          <p className="note">
            A skill is a folder with a <span className="mono">SKILL.md</span>. The server stores the bundle by digest and works out its risk tier from what it ships. Another owner
            approves each new version before runs may use it; tier 0 skills at project scope need no review.
          </p>
        </div>
        <div className="join-out">
          <div className="join-out-head">
            <span className="mono">shell</span>
          </div>
          <pre className="mono">
            {[
              "bloomery skill push ./skills/api-standard \\",
              "  --scope org --version 1.0.0",
              "bloomery skill list",
              "bloomery skill approve api-standard --scope org",
            ].join("\n")}
          </pre>
        </div>
      </section>
    </>
  );
}

function Row({ skill: s }: { skill: SkillReview }) {
  const qc = useQueryClient();
  const approve = useMutation({
    mutationFn: () => api.resources.approveSkill({ scope: s.scope, name: s.name }, idem()),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["skills"] }),
  });
  const t = tier(s.riskTier);
  const [open, setOpen] = useState(false);
  return (
    <Fragment>
      <tr className={s.sunset ? "muted" : undefined}>
        <th scope="row">
          <button type="button" className="linkish strong" aria-expanded={open} onClick={() => setOpen(!open)} disabled={s.riskTier < 0} title={s.riskTier < 0 ? "bundle not pushed to this server" : "show files"}>
            {open ? "▾" : "▸"} {s.name}
          </button>
          {s.version && <span className="tag" style={{ marginLeft: "var(--space-2)" }}>v{s.version}</span>}
          {s.description && <span className="sub">{s.description}</span>}
          {s.deprecated && <span className="sub warn-text">Deprecated: {s.deprecated}</span>}
          {s.sunset && <span className="sub warn-text">Sunset {s.sunset}</span>}
        </th>
        <td className="mono">{s.scope}</td>
        <td>
          <span className={`chip ${t.tone}`}>
            {t.label}
          </span>
          <span className="sub">{t.hint}</span>
        </td>
        <td>
          <span className={`chip ${stateTone(s.state)}`}>{s.state}</span>
          {s.approvedBy && (
            <span className="sub" title={when(s.approvedAt)}>
              by {s.approvedBy} · {ago(s.approvedAt)}
            </span>
          )}
        </td>
        <td>
          <span className="mono" title={s.digest}>
            {shortDigest(s.digest)}
          </span>
          {s.pushedBy && (
            <span className="sub" title={when(s.pushedAt)}>
              {files(s.files)} · {bytes(s.sizeBytes)} · pushed by {s.pushedBy}
            </span>
          )}
        </td>
        <td className="mono">{s.owners.join(", ") || <span className="note">scope admins</span>}</td>
        <td className="num">
          {s.canApprove && (
            <button className="btn primary small" disabled={approve.isPending} onClick={() => approve.mutate()}>
              Approve
            </button>
          )}
          <ErrorNote error={approve.error} />
        </td>
      </tr>
      {open && (
        <tr className="detail">
          <td colSpan={7}>
            <SkillFiles scope={s.scope} name={s.name} digest={s.digest} />
          </td>
        </tr>
      )}
    </Fragment>
  );
}
