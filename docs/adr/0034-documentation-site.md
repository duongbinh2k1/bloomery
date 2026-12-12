# 0034 — Documentation site built from docs/ in place

- Status: Accepted
- Date: 2026-12-12

## Context

The guides, the design and the ADRs are Markdown under `docs/`, read on
GitHub. That works for contributors but not for someone evaluating the
project: there is no search, no navigation between guides and no page
that says where Bloomery fits next to other tools.

Constraints:

- `docs/en` is canonical and `docs/vi` mirrors it (CLAUDE.md). The site
  must read those files where they are. A second copy would drift.
- The files have no front matter; each starts with a `# Title`.
- Guides link to each other and to ADRs with relative paths that must
  keep working on GitHub.
- The project already needs Node for `web/`; nothing else should be added
  to a Go contributor's setup.

## Decision

- VitePress 1.6 (the stable line) in its own package, `site/`, with
  `srcDir: ../docs`. VitePress takes the page title from the first
  heading, resolves relative `.md` links, and fails the build on a dead
  link, which doubles as a link check for the docs.
- Locales follow the folders: English under `/en/`, Vietnamese under
  `/vi/`. The ADRs, design notes and security review are English only,
  as they are today. `/` redirects to `/en/`.
- Published: guides, DESIGN, ADRs (not the template), the security review
  and the performance notes. Not published: PROGRESS, BACKLOG and the
  implementation plan, which are working documents.
- Two new pages per language: a home page (`index.md`) and a comparison
  page that says what Bloomery adds to agent CLIs, hosted coding agents,
  agent platforms and workflow engines, and when not to use it.
- Search is VitePress's built-in local index; no external service.
- `.github/workflows/docs.yml` builds the site on every change to `docs/`
  or `site/` and deploys `main` to GitHub Pages.

## Consequences

- One source for docs; the site cannot drift from GitHub.
- A dead link in any published page fails CI.
- `site/` is a second Node package with its own lockfile, kept apart from
  `web/` so a docs tool upgrade cannot break the UI build.
- The home and comparison pages are new docs to keep in both languages.

## Alternatives considered

- **Starlight (Astro).** Strong i18n, but every page needs a `title` in
  front matter and content lives in `src/content/docs`. We would have to
  edit every file or copy them, against the single-source rule.
- **Docusaurus.** Heavier (React, MDX); MDX is stricter than the plain
  Markdown on GitHub, and its i18n expects a separate `i18n/` tree.
- **MkDocs Material.** Adds Python to the toolchain; the theme is in
  maintenance mode.
- **VitePress 2.** Still alpha.
