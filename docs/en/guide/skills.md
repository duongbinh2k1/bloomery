# Skills and MCP servers

Agents get two kinds of add-ons:

- **Skills** are [Agent Skills](https://agentskills.io): a folder with a
  `SKILL.md` and maybe scripts and reference files. They teach an agent how
  your organization does things.
- **MCP servers** give an agent tools, such as searching Jira or reading
  a wiki.

Both can do real damage: a skill ships code that runs in the sandbox, and
an MCP server can change what its tools do after you looked at them.
Bloomery therefore handles them like dependencies. They are pinned by
digest, someone other than the author reviews them, policy limits them,
and the evidence of each task lists them. The design is in
[ADR 0025](../../adr/0025-skill-and-mcp-registry.md).

## How a skill gets to an agent

```mermaid
flowchart LR
  A["skill push<br/>(author)"] --> B["Server stores the bundle<br/>by digest, works out<br/>its risk tier"]
  B --> C["Skill resource<br/>pinned to the digest"]
  C --> D["Another owner approves<br/>(CLI, Skills page or Inbox)"]
  D --> E["Run starts: snapshot<br/>freezes name → digest"]
  E --> F["Runner fetches the bundle,<br/>checks the digest,<br/>installs it via the harness"]
  F --> G["Attestation lists<br/>the skills used"]
```

1. **Push.** `bloomery skill push ./skills/api-standard --scope org --version 1.0.0`
   packs the folder into a canonical tar, uploads it, and applies a `Skill`
   resource pinned to the bundle's `sha256` digest. The server refuses a
   bundle that looks like it holds a secret.
2. **Risk tier.** The server works out the tier from what the bundle ships,
   not from what the author declares:

   | Tier | Means |
   |---|---|
   | 0 | instructions only |
   | 1 | ships scripts |
   | 2 | reaches the network or MCP tools |

3. **Review.** A bundle can be used only once one of the skill's `owners`
   approves it. An owner is a user, `unit:<path>` (that unit's admins) or
   `project:<name>` (that project's owners). With no owners listed, an admin of the skill's scope
   approves it. The approver can be neither the person who pushed the
   bundle nor the author of the Skill's current revision. A tier 0 skill at
   project scope needs no review. Approve with
   `bloomery skill approve api-standard --scope org`, on the **Skills**
   page, or in the **Inbox**, where skills waiting on you appear next to
   run approvals. Read the bundle first: the Inbox and the Skills page show
   its files and flag scripts, and `bloomery skill show api-standard
   --scope org [--file scripts/lint.sh]` does the same from a terminal.
4. **Freeze.** When a run starts, its snapshot records
   `name → {digest, riskTier}` for every skill its agent profiles use.
   Pushing a new version later does not change a running run.
5. **Install.** The runner may fetch only the bundles that the JobSpec of
   the task it leased names. It checks each one against its digest and
   hands it to the harness. Claude Code, for example, gets it as a
   user-level skill in its config directory inside the sandbox.
6. **Evidence.** The task's signed attestation lists each skill's name and
   digest.

A profile uses skills by name. The nearest scope wins:

```yaml
apiVersion: bloomery.dev/v1alpha1
kind: AgentProfile
metadata: {name: coder, scope: unit/payments}
spec:
  harness: claude-code
  skills: [api-standard, deploy-check]
  mcpServers: [jira]
```

### Publishing from git or a registry

Instead of pushing from your machine, a Skill can name where its bundle
lives, and the server fetches it when the Skill is applied
([ADR 0076](../../adr/0076-skill-sources-and-mcp-images.md)):

```yaml
apiVersion: bloomery.dev/v1alpha1
kind: Skill
metadata: {name: api-standard, scope: unit/payments}
spec:
  source:
    git: {url: https://git.example.com/skills.git, commit: 3f0c9a7…(40 hex), path: skills/api-standard}
    # or: oci: registry.example.com/skills/api-standard:1.4.0
  digest: sha256:…
  owners: [alice]
```

- A git source names a full commit id. Branches and tags are refused,
  because they move.
- Apply without `digest` first. The server answers with the digest the
  source resolves to. Read the bundle, then paste the digest in. If the
  source later resolves to other bytes (a moved tag), the apply is refused.
  A digest that was already fetched is never fetched again, so a run always
  gets the bytes that were reviewed.
- An OCI artifact has one layer: a tar of the skill directory, of media
  type `application/vnd.bloomery.skill.v1.tar` (or `+gzip`). The generic
  OCI layer types are accepted too, for example
  `oras push registry.example.com/skills/api-standard:1.4.0 skill.tar:application/vnd.bloomery.skill.v1.tar`.
- The fetched bundle goes through the same checks as a push: secret scan,
  risk tier, and review. Whoever applied the Skill counts as its pusher,
  so someone else approves it.
- Fetching is off until an operator lists hosts in server.yaml. Credentials
  for private repositories and registries are secret names bound to a host
  there, never in the Skill:

  ```yaml
  skills:
    sources:
      allowedHosts: [git.example.com, registry.example.com]
      credentials:
        registry.example.com: {usernameEnv: SKILLS_REGISTRY_USER, passwordEnv: SKILLS_REGISTRY_TOKEN}
  ```

  Only the server needs to reach these hosts. Runners still get bundles
  from the server by digest. `bloomery skill list` and the AI inventory
  (`bloomery report inventory`) show where each bundle came from.

### Sharing and lifecycle

- `sharedWith: [unit/platform, project/shop]` lets other units or projects
  see a skill, read-only.
- `deprecated: "use api-standard v2"` adds a warning to new runs that use
  the skill.
- `sunset: 2027-03-01` makes new runs refuse the skill from that day (UTC).
- `skill push` keeps the existing owners and sharing when it updates a
  Skill.

### Policy

| Field | Merge | Example |
|---|---|---|
| `skills.required` | lists can only grow | every agent in the org uses `secure-coding` |
| `skills.allowed` | lists can only shrink | only these skills in this unit |
| `skills.maxRiskTier` | lowest wins | no tier 2 skills in production projects |
| `skills.maxActive` | lowest wins | at most 20 skills per agent (the default) |

These are checked when a task is created. A name in mandatory
`skills.required` cannot be shadowed: a Skill with that name below the
layer that requires it is rejected when applied, and so is a Policy that
requires a name already defined below it. See [policies](policies.md) for
how layers merge.

## MCP servers

```yaml
apiVersion: bloomery.dev/v1alpha1
kind: McpServer
metadata: {name: jira, scope: unit/payments}
spec:
  transport: http
  url: https://mcp.example.com/mcp
  toolPins: {search: 3f0c…, create_issue: 9a71…}
  owners: [alice, unit:payments]
```

- **Review** ([ADR 0027](../../adr/0027-mcp-server-review.md)). A run can
  use an McpServer only once its current spec is approved: by an owner (a
  user, `unit:<path>` or `project:<name>`), or with none listed by an admin
  of its scope, and never by whoever wrote the change. A new URL, command or
  set of pins (or, for an image server, a new image, env or egress) needs a new review; editing `owners` or `description` does
  not. Approve with `bloomery mcp approve jira --scope unit/payments` or in
  the **Inbox**; `bloomery mcp list` shows each server's state.

- **http servers** are reached only through the runner's MCP gateway. The
  sandbox gets a random URL for each task. The gateway adds credentials
  that live in `runner.yaml`, never in the sandbox.
- **Tool pins** are the tools someone reviewed, each one a hash of its
  name, description and input schema. `bloomery mcp pin <url>` prints them.
  The gateway refuses calls to tools that are not pinned. If the server
  changes a pinned tool's description or schema (tool poisoning), the
  gateway answers with an error instead of the new list. Either case fails
  the task with `mcp_pin_mismatch` before anything is pushed. The server
  records it as its own audit entry (`mcp.pin_mismatch`) and event
  (`dev.bloomery.mcp.pin_mismatch`), so a webhook can alert whoever owns
  the server.
- **stdio servers** given as a `command` run inside the sandbox, with no
  credentials and no network.
- **stdio servers as images** ([ADR 0076](../../adr/0076-skill-sources-and-mcp-images.md))
  run next to the sandbox, never inside it. The runner starts the image,
  pinned by digest, as a helper container: read-only, no capabilities, no
  mounts, and no network unless the McpServer lists `egress` (`host:port`).
  The agent reaches it through the same gateway, so tool pins and the
  per-tool counts apply. Plain settings go in `env`; credentials come from
  `runner.yaml` `mcpServers.<name>.envFromSecrets` and reach the helper
  only. A review covers the image digest, `command`, `env` and `egress`.
  Pin its tools with `bloomery mcp pin --image <ref> -- <args>`. A runner
  whose sandbox cannot run helpers (only the docker sandbox can) fails the
  task as `unsupported` and never drops the server.
- `mcp.allowedServers` in policy limits which servers a project may use.
- The attestation counts calls and errors per server and tool.

Setting up the gateway on a runner is covered in the
[operations guide](operations.md#mcp-servers).
