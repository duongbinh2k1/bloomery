# 0032 — Scanning task changes for secrets before they are pushed

- Status: Accepted
- Date: 2026-12-12

## Context

Agents write credentials into code. GitGuardian's 2026 secrets report
found that public commits co-authored by Claude Code leaked secrets at
about twice the baseline rate. Other studies find keys in agent settings,
memory and MCP configuration files that end up committed.

Bloomery pushes every task's change to the run branch and then opens a
merge request. A secret that reaches the branch is exposed: it stays in
the history and in every mirror, even when a reviewer later rejects the
change. Review is too late; the check has to run on the runner, before
the push.

Several existing rules shape the decision:

- Protected paths (DESIGN §17.1) already show the pattern. The runner
  checks the workspace's changes after the agent, and a hit fails the task
  with nothing pushed.
- Anything an agent can edit cannot be trusted to configure the check. An
  agent could add an allowlist file to the repository, or put a
  `gitleaks:allow` comment next to the secret.
- Logs, errors and evidence never carry credentials (CLAUDE.md).

For the detector, writing rules ourselves would mean maintaining hundreds
of provider-specific patterns. Betterleaks is the successor to Gitleaks by
the same author, MIT-licensed and pure Go. Its default rule set comes from
Gitleaks, and it is built to be embedded as a library. v1 is stable; v2 is
still a release candidate.

## Decision

### When and what

The runner scans every task that commits (agent and script tasks) after
the work and before `commitAndPush`:

- It scans the files the task changed relative to the base commit,
  including untracked files.
- It skips deleted files and files over 1 MiB. Binary files are skipped by
  a NUL-byte check.
- It uses Betterleaks v1 with its default rules. Inline
  `betterleaks:allow` and `gitleaks:allow` comments are ignored, so the
  agent cannot mark its own secret as allowed. No ignore or baseline file
  is read from the workspace.

### On a finding

The task fails with code `secret_detected` and nothing is pushed. The
error lists each finding as `path:line (rule)` and never includes the
secret, the matched text or the line's content. The usual failure path
then applies: the node fails, the run's evidence records the failed task,
and a person sees the message in the UI or CLI.

Scanning is always on; no policy field turns it off. A project that keeps
fake keys in test fixtures lists their paths in
`Project.spec.verify.secretAllow` (globs, the same syntax as
`protectedPaths`). The list lives in the project resource, which goes
through admission and audit, never in the repository. It travels in the
JobSpec's `scan` section, so the evidence digest covers it. That section
is present for every task that commits, script tasks included, which have
no verify section.

### Placement

The detector sits behind a small interface inside the runner
(`secretScanner`). It is a check the runner always runs, like protected
paths, not an integration an installation chooses. If installations ask
for another engine (GitGuardian, an internal scanner), the interface
moves to `pkg/plugin` with a conformance test.

## Consequences

- An agent that writes a real-looking key fails its task instead of
  leaking it. A person removes or allowlists it and re-runs the node.
- False positives fail tasks too. Betterleaks' default allowlists (lock
  files, common placeholders) keep this low; `secretAllow` covers the rest.
- Not covered:
  - Secrets in task logs and verify reports: ADR 0033 redacts them.
  - Personal data (names, emails, customer records): pattern rules are
    unreliable for it. It needs its own design with data classification
    (BACKLOG).
  - Secrets the agent sends to the model or the network during the task:
    egress rules and the gateway are the control there, not this scan.
- The binary grows by about 8 MB (42 to 50 MB) with Betterleaks and its
  dependencies, all pure Go.
- Feeding a finding back to the agent as a fix round, like a failing
  check, would save a re-run. It is left out so that a secret never
  passes through another model turn.
