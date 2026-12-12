# 0050 — Check rules shipped in the Pack

- Status: Accepted
- Date: 2026-12-12

## Context

When several agents build stories of one feature in parallel, each one
passes its own checks and the results still drift apart: duplicated
helpers, a module that ignores the project's layering, a lint rule turned
off for one file. The project's verify commands (DESIGN §17) come from the
Project resource, out of the agent's reach, but the files those commands
read (`.golangci.yml`, an architecture rules file, a duplication
threshold) live in the repository the agent edits. An agent that is told
"make the checks pass" can loosen them, and protected paths (ADR 0040)
only stop that where someone listed the file.

Organizations already ship shared rules this way elsewhere: a policy
bundle pinned by revision and pushed read-only to every agent that
enforces it ([OPA bundles](https://www.openpolicyagent.org/docs/management-bundles)),
or a shared lint configuration mounted into a build as a read-only volume
([Kubernetes volumes](https://kubernetes.io/docs/concepts/storage/volumes/)).
A Pack is Bloomery's unit of organization-wide practice (ADR 0031), and
Skills (ADR 0025) already give it content-addressed bundles.

## Decision

1. **Bundle format.** The canonical tar of Skills moves to `pkg/bundle`
   (sorted paths, normalized modes, sha256 digest, 4 MiB and 200 files,
   secret scan). A Skill is a bundle with a `SKILL.md`; check rules are a
   bundle of any files.
2. **Pack field.** `Pack.spec.checkRules: {digest}` pins one bundle. It is
   pushed with `bloomery check-rules push <dir>` (`ResourceService.
   PushCheckRules`), which prints the digest to put in the Pack. Admission
   rejects a Pack naming a bundle the server does not hold. Changing the
   rules is applying a new Pack revision: the same authorization, audit
   and revision history as any other change to the pack. A push alone
   changes nothing a run sees, so it is not audited.
3. **Frozen per run.** The run snapshot records `checkRules`: pack name →
   digest, for every pack the project uses. A pack changed after the run
   started does not change its checks (DESIGN §3.3).
4. **JobSpec.** The verify section lists `rules: [{pack, digest}]`, sorted
   by pack, for agent tasks and for integrate tasks that verify or let an
   agent fix conflicts. The key is absent when no pack ships rules. The
   JobSpec digest in the attestation therefore names the rules a task was
   checked with.
5. **Runner.** The runner fetches each bundle with
   `RunnerService.FetchCheckRules` (only digests the leased task's
   JobSpec names), checks it against its digest, writes it outside the
   workspace with read-only files, and mounts that directory read-only at
   `/bloomery/check-rules`, one directory per pack, named by
   `$BLOOMERY_CHECK_RULES`. Verify commands read the rules from there,
   e.g. `golangci-lint run --config $BLOOMERY_CHECK_RULES/go-service/golangci.yml`.
   The agent can read the rules too, which is the point: it should follow
   them.
6. **Read-only or nothing.** A sandbox provider must either enforce a
   read-only mount or refuse to create the sandbox with
   `sandbox.ErrNotSupported`; the sandbox conformance suite checks this
   for every provider. The process sandbox cannot enforce it and refuses,
   so a task with check rules fails on it with a message naming a
   container sandbox. Before this ADR the process sandbox silently
   ignored `ReadOnly`, which nothing relied on.

## Alternatives

- **Copy the rules into the workspace before verify.** The agent's
  commands run in the same sandbox and could still edit the copy between
  being written and being read; a mount the kernel keeps read-only cannot
  be edited.
- **A new resource kind for rules.** A Pack already carries what an
  organization standardizes (workflows, roles, artifact types, policy)
  and who may change it; a separate kind would need its own scope,
  versioning and authorization for no gain.
- **Approval by a second person, as for Skills.** Skills reach the agent
  as instructions and may run scripts or the network, so a second owner
  approves them. Rules reach only the project's own verify commands and
  are changed by whoever may change the pack; the Pack's revision history
  records who did.

## Consequences

- `sandbox.Mount.ReadOnly` now has a guarantee: enforced or refused. The
  example external plugin refuses too. DESIGN §23 states it.
- Rules apply to the project's verify commands only where those commands
  read them from `$BLOOMERY_CHECK_RULES`; the project's verify
  configuration decides which rules are used, the pack decides what they
  say.
- Runs on the process sandbox cannot use check rules. That is the dev
  sandbox; the docker sandbox and other container providers can.
- Checks still run in the agent's sandbox, so the agent could influence
  how they run (security review gap 5). Running them again in a fresh
  sandbox (BACKLOG "Verify in a fresh sandbox") builds on this.
