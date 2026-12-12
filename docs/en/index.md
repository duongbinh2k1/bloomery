---
layout: home
title: Bloomery
hero:
  name: Bloomery
  text: Run AI agents through your delivery process, not around it.
  tagline: Agents write code in sandboxes, gates check their work, people approve, CI signals, merge requests open. Every step runs under layered policy, a spending cap and signed evidence.
  image:
    light: /screenshots/run-detail-light.png
    dark: /screenshots/run-detail-dark.png
    alt: A run in the Bloomery UI with an agent, a gate, a review, a foreach over stories, tests and a wait for CI
  actions:
    - theme: brand
      text: Quickstart
      link: /en/guide/quickstart
    - theme: alt
      text: How it compares
      link: /en/comparison
    - theme: alt
      text: GitHub
      link: https://github.com/duongbinh2k1/bloomery
features:
  - title: Workflows as graphs
    details: Agent, script, gate, human, wait, foreach and action nodes, with bounded loops and parallel stories integrated in order.
    link: /en/guide/workflows
  - title: Policy that only tightens
    details: Organization → Unit → Pack → Project → Workflow → Node. A lower layer that loosens a mandatory limit is rejected when it is applied.
    link: /en/guide/policies
  - title: Agents in sandboxes, keys outside
    details: Network blocked by default, credentials short-lived, changes scanned for secrets before push, results signed by the runner outside the sandbox.
    link: /en/DESIGN#_13-sandbox
  - title: Self-verification
    details: The project's own checks run after the agent and failures go back to it until a fix budget runs out. Tests can be protected from edits.
    link: /en/guide/workflows#verification
  - title: Skills and MCP under review
    details: Skills pinned by digest and MCP tools pinned by schema, usable only after someone other than the author approves them.
    link: /en/guide/skills
  - title: Any agent, any infrastructure
    details: Claude Code, Codex or any CLI; process, Docker or your own sandbox; GitHub, GitLab, Bitbucket or a local Git host; approvals in Slack or Teams; Jira tickets; secrets from Vault, AWS or GCP. All external parts are plugins.
    link: /en/guide/plugins
---
