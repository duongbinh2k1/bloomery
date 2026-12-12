import { lazy, Suspense } from "react";

// The renderer and its parser load only when a Markdown artifact is shown.
const MarkdownRender = lazy(() => import("./MarkdownRender"));

/** Markdown written by agents and people, shown to approvers. */
export function Markdown({ text }: { text: string }) {
  return (
    <Suspense fallback={<pre className="doc">{text}</pre>}>
      <MarkdownRender text={text} />
    </Suspense>
  );
}
