import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { artifactKind } from "./ArtifactView";
import MarkdownRender from "./MarkdownRender";

const html = (text: string) => renderToStaticMarkup(<MarkdownRender text={text} />);

describe("MarkdownRender", () => {
  it("renders headings, lists, tables and code", () => {
    const out = html("# Spec\n\n- one\n- **two**\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n```go\nx := 1\n```\n");
    expect(out).toContain("<h1>Spec</h1>");
    expect(out).toContain("<li><strong>two</strong></li>");
    expect(out).toContain("<table>");
    expect(out).toContain('<code class="language-go">');
  });

  it("does not render raw HTML from the document", () => {
    const out = html('Hi <script>alert(1)</script> <img src=x onerror="alert(1)"> <b>bold</b>');
    expect(out).not.toContain("<script");
    expect(out).not.toContain("<img");
    expect(out).not.toContain("<b>");
  });

  it("drops script URLs from links", () => {
    const out = html("[click](javascript:alert(1)) [data](data:text/html,x)");
    expect(out).not.toContain("javascript:");
    expect(out).not.toContain("data:text/html");
  });

  it("never loads images, so they cannot send data out", () => {
    const out = html("![chart](https://evil.example/p.png?secret=1)");
    expect(out).not.toContain("<img");
    expect(out).toContain("[image: chart (https://evil.example/p.png?secret=1)]");
  });

  it("opens links without a referrer or opener", () => {
    expect(html("[docs](https://example.com)")).toContain(
      '<a href="https://example.com" target="_blank" rel="noopener noreferrer nofollow">docs</a>',
    );
  });
});

describe("artifactKind", () => {
  it("picks Markdown by media type or extension", () => {
    expect(artifactKind({ mediaType: "text/markdown", path: "x" })).toBe("markdown");
    expect(artifactKind({ mediaType: "text/plain", path: "docs/Spec.MD" })).toBe("markdown");
    expect(artifactKind({ mediaType: "application/json", path: "a.json" })).toBe("text");
    expect(artifactKind({ mediaType: "image/png", path: "a.png" })).toBe("binary");
  });
});
