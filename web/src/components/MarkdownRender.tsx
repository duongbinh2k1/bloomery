import ReactMarkdown, { type Components } from "react-markdown";
import remarkGfm from "remark-gfm";

// Agents write these documents, so they are untrusted. react-markdown
// escapes raw HTML and drops javascript: and other unsafe URLs by default;
// on top of that, images are never loaded (a remote image would send the
// approver's browser to any host, with data in its URL) and links open in
// a new tab without a referrer or a handle back to Bloomery.
const components: Components = {
  img: ({ alt, src }) => (
    <span className="md-image" title="Images in artifacts are not loaded">
      [image{alt ? `: ${alt}` : ""}
      {typeof src === "string" && src ? ` (${src})` : ""}]
    </span>
  ),
  a: ({ href, children }) => (
    <a href={href} target="_blank" rel="noopener noreferrer nofollow">
      {children}
    </a>
  ),
};

/** Renders untrusted Markdown; loaded on demand (see Markdown). */
export default function MarkdownRender({ text }: { text: string }) {
  return (
    <div className="md">
      <ReactMarkdown remarkPlugins={[remarkGfm]} components={components}>
        {text}
      </ReactMarkdown>
    </div>
  );
}
