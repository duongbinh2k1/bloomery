import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import type { Artifact } from "@gen/run_pb";
import { api } from "../api";
import { ErrorNote } from "./ui";
import { Markdown } from "./Markdown";

const TEXT = /^(text\/|application\/(json|yaml|x-yaml|xml|toml))|markdown/;

/** How an artifact is shown: rendered Markdown, plain text, or not at all. */
export function artifactKind(a: Pick<Artifact, "mediaType" | "path">): "markdown" | "text" | "binary" {
  if (/markdown/.test(a.mediaType) || /\.(md|markdown)$/i.test(a.path)) return "markdown";
  return TEXT.test(a.mediaType) ? "text" : "binary";
}

function nodeLabel(a: Artifact): string {
  return `${a.nodeKey}${a.itemIndex !== undefined ? `[${a.itemIndex}]` : ""}`;
}

/** The content of one artifact of a run, fetched when shown. */
export function ArtifactContent({ runId, artifact }: { runId: string; artifact: Artifact }) {
  const kind = artifactKind(artifact);
  const content = useQuery({
    queryKey: ["artifact", runId, artifact.id],
    queryFn: () => api.runs.getArtifact({ runId, id: artifact.id }),
    enabled: kind !== "binary",
    staleTime: Infinity, // an artifact never changes
  });
  if (kind === "binary") {
    return (
      <p className="note">
        Binary content ({artifact.size.toString()} bytes, {artifact.mediaType}).
      </p>
    );
  }
  if (content.error) return <ErrorNote error={content.error} />;
  if (!content.data) return <p className="note">Loading…</p>;
  const text = new TextDecoder().decode(content.data.content);
  return kind === "markdown" ? <Markdown text={text} /> : <pre className="doc">{text}</pre>;
}

/** The artifacts a decision is about, one open at a time (the newest first). */
export function ArtifactPicker({ runId, artifacts }: { runId: string; artifacts: Artifact[] }) {
  const [open, setOpen] = useState<string | undefined>(artifacts[0]?.id);
  const shown = artifacts.find((a) => a.id === open);
  if (artifacts.length === 0) return null;
  return (
    <section className="stack artifacts-review" aria-label="What you are deciding on">
      <div className="row artifact-picks" role="tablist">
        {artifacts.map((a) => (
          <button
            key={a.id}
            type="button"
            role="tab"
            aria-selected={a.id === open}
            className={`btn small${a.id === open ? " selected" : ""}`}
            onClick={() => setOpen(a.id === open ? undefined : a.id)}
            title={`${nodeLabel(a)} · ${a.size.toString()} bytes`}
          >
            <span className="mono">{a.path}</span> <span className="note">{nodeLabel(a)}</span>
          </button>
        ))}
      </div>
      {shown && (
        <div className="panel sunk artifact-body" role="tabpanel">
          <ArtifactContent runId={runId} artifact={shown} />
        </div>
      )}
    </section>
  );
}
