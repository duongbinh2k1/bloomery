import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api } from "../api";
import { bytes, tier } from "../lib/skills";
import { ErrorNote } from "./ui";

/** The files of a Skill's current bundle, for reviewers: a list and the picked file's text. */
export function SkillFiles({ scope, name, digest }: { scope: string; name: string; digest: string }) {
  const q = useQuery({
    queryKey: ["skill-bundle", scope, name, digest],
    queryFn: () => api.resources.getSkillBundle({ scope, name }),
    staleTime: Infinity,
  });
  const files = q.data?.files ?? [];
  const riskiest = [...files].sort((a, b) => b.riskTier - a.riskTier)[0];
  const [picked, setPicked] = useState<string>();
  const shown = files.find((f) => f.path === picked) ?? files.find((f) => f.path === "SKILL.md") ?? riskiest;
  if (q.error) return <ErrorNote error={q.error} />;
  if (!q.data) return <p className="note">Loading the bundle…</p>;
  return (
    <div className="skill-files">
      <nav className="skill-file-list" aria-label={`Files in ${name}`}>
        {files.map((f) => {
          const t = tier(f.riskTier);
          return (
            <button key={f.path} type="button" aria-current={f.path === shown?.path} onClick={() => setPicked(f.path)}>
              <span className="mono">{f.path}</span>
              <span className="skill-file-meta">
                {f.riskTier > 0 && <span className={`chip ${t.tone}`}>{t.hint}</span>}
                <span className="note">{bytes(f.size)}</span>
              </span>
            </button>
          );
        })}
      </nav>
      {shown && (
        <div className="skill-file-view">
          <div className="skill-file-head">
            <span className="mono">{shown.path}</span>
            <span className="note mono">{shown.mode.toString(8).padStart(4, "0")}</span>
            {shown.truncated && <span className="warn-text">cut at {bytes(shown.text.length)} of {bytes(shown.size)}</span>}
          </div>
          {shown.binary ? <p className="note">Binary file, {bytes(shown.size)}. Not shown.</p> : <pre className="doc">{shown.text}</pre>}
        </div>
      )}
    </div>
  );
}
