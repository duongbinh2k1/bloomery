# 0076 — Skill sources from git and OCI; stdio MCP servers as pinned images

- Status: Accepted
- Date: 2026-12-13
- Amends: ADR 0025 (publishing, MCP servers), ADR 0027 (what is approved),
  DESIGN §6.4, §12.3, §13.1, §19.2, §22.2, §23.1

## Context

ADR 0025 promised two things the registry does not do yet:

- A Skill names where its bundle comes from (`oci://…` or a git
  repository), and the server fetches it. Today `spec.ref` is
  informational; a bundle reaches the server only through
  `bloomery skill push`, from someone's laptop. The source a Skill claims
  is not checked, so the AI inventory (ADR 0049) cannot say where a
  bundle came from.
- stdio MCP servers run as pinned artifacts. Today a stdio McpServer is a
  command run inside the agent's sandbox: whatever binary the sandbox
  image has under that name, without credentials (the sandbox holds none)
  and without network (the sandbox has none), and outside the MCP gateway,
  so tool pins, call counts and the pin-mismatch audit do not apply.

Constraints from DESIGN §3 and earlier decisions: runners and sandboxes
never need registry or git access for skills (ADR 0025); a moved tag or
branch must never change what a run gets (§3.3); resources never hold
credentials, at most a name resolved on the process that uses it
(ADR 0038); the sandbox holds no credentials and no keys (§13).

## Decision

### Part 1: Skill sources

**Spec.** `SkillSpec.source` names one of:

```yaml
source:
  git: {url: https://git.internal/skills.git, commit: <40 or 64 hex>, path: skills/api-standard}
# or
source:
  oci: registry.internal/skills/api-standard:1.4.0     # a tag, or @sha256:<manifest digest>
digest: sha256:…   # required with a source
```

A git source names a full commit id, never a branch or tag. `digest` is
the canonical bundle digest (ADR 0025 step A1), as for a pushed bundle;
with a source and no digest, the apply is refused with the digest the
source currently resolves to, so pinning is one copy and paste.

**The server fetches, when the Skill is applied.** The API's `Apply`
fetches the source before calling the resource service, outside the
resource write lock and its transaction, and only when no bundle with that
digest was fetched from that source before. It rebuilds the canonical
bundle from what it fetched and refuses the apply unless its digest equals
`spec.digest`: a moved tag yields other bytes, so another digest, so a
refusal, never another bundle. The bundle then goes through exactly what a
push goes through (canonical form, `SKILL.md`, limits, secret scan, risk
tier) and is stored in the artifact store, where runners fetch it by
digest as before. Runners and sandboxes still never reach a registry or a
git server.

**Provenance is recorded, and checked by admission.** A new table
`skill_bundle_sources (digest, source, resolved, fetched_by, fetched_at)`
records each source a bundle was fetched from (`resolved` is the OCI
manifest digest for an OCI source, the commit for git). Admission refuses
a Skill with a source unless that `(digest, source)` row exists, so a
Skill can only claim a source the server itself fetched those bytes from.
The user whose apply fetched a new bundle is its pusher, so separation of
duties is unchanged: neither the pusher nor the author of the Skill's
revision may approve it. Approval stays per `(scope, name, digest)`.

**Delivery and evidence.** The run snapshot's frozen skill, the JobSpec's
`agent.skills[]`, and the task attestation's `skills[]` gain `source` (the
canonical string `git+<url>@<commit>//<path>` or `oci://<ref>`, empty for
a pushed bundle). The AI inventory reports it next to the digest and the
approvals. `ListSkills` returns it and the Skills page shows it.

**Server configuration.** Fetching is off until server.yaml allows hosts:

```yaml
skills:
  sources:
    allowedHosts: [git.internal, registry.internal]
    credentials:
      registry.internal: {usernameEnv: SKILLS_REGISTRY_USER, passwordEnv: SKILLS_REGISTRY_TOKEN}
```

- A source whose host is not listed is refused before any connection, so a
  resource cannot make the server reach internal addresses (SSRF).
  Plain `http://` (git) is accepted only for loopback hosts.
- Credentials are bound to a host by the operator, not chosen by the
  resource: a Skill cannot make the server send a credential to a host of
  its choosing. Values are secret names resolved through the server's
  secrets host (ADR 0038) at each fetch, so a rotation needs no restart.
  Git receives them as an `http.extraHeader` through `GIT_CONFIG_*`
  variables (never on the command line or in a URL); OCI through basic
  auth. Nothing logs them; errors name the host, not the credential.
- Git runs with a fresh `HOME`, no system config, no terminal prompt,
  `GIT_ALLOW_PROTOCOL=http:https`, and a two-minute timeout; it fetches the
  one commit (falling back to all refs when the server does not serve
  commits by id) into a temporary repository and reads the path with
  `git archive`. Submodules and LFS objects are not followed.
- OCI: one manifest, at most one layer, of media type
  `application/vnd.bloomery.skill.v1.tar` (or `+gzip`, or the generic OCI
  layer types), at most the bundle size limit both compressed and
  expanded. Directory entries are skipped; links and other entry types are
  refused, as for a push.
- The server needs outbound HTTPS to the allowed hosts. Runners and
  sandboxes need nothing new. Git does not follow redirects; OCI blob
  downloads follow the registry's redirects, since registries serve blobs
  from their storage hosts, and the layer's digest is checked either way.
- Applying with `--dry-run` still fetches and stores a new bundle (as a
  push would); nothing a run sees changes until a Skill is applied.

Signature verification of OCI skills (cosign, ADR 0024) is not part of
this decision: the review is the gate, and the digest pins what was
reviewed. It can be added on top of the same fetch.

### Part 2: stdio MCP servers as pinned images

**Spec.** A stdio McpServer may name an `image`, which must be pinned by
digest (`<repo>[:tag]@sha256:<hex>`). With an image, `command` replaces the
image's default arguments (the entrypoint is kept), `env` holds plain,
reviewed values, `egress` is the helper's own `host:port` allowlist, and
`toolPins` are allowed (the gateway fronts it). Without an image, a stdio
server runs inside the sandbox as before. Admission refuses `image`,
`env` or `egress` on http servers and an image without a digest.

**Review covers the image.** The approved digest (ADR 0027) is the spec
without owners and description, so image, command, env, egress and pins
are all covered: changing any of them needs a new approval.

**Credentials stay on the runner.** runner.yaml
`mcpServers.<name>.envFromSecrets: {VAR: SECRET_NAME}` names secrets the
runner resolves (ADR 0038) and passes to the helper's environment only,
through an env file. They are never in the resource, the snapshot, the
JobSpec, the sandbox, logs or the attestation.

**The runner starts the helper next to the sandbox, never inside it.** A
new optional interface on a sandbox:

```go
type StdioService struct {
    Name    string
    Image   string            // pinned by digest
    Command []string
    Env     map[string]string
    Egress  EgressPolicy      // empty: no network
}
type StdioAttacher interface {
    AttachStdio(ctx context.Context, svc StdioService) (io.ReadWriteCloser, error)
}
```

Why not the existing `sandbox.Attacher` (ADR 0018, used by data `seed`):
its `Service` has no command and no stdio, only a port the sandbox reaches
by host name on its private `--internal` network. A stdio server listens on
no port; overriding its arguments needs a command; and a helper on the
sandbox's network would be reachable by the agent directly, around the
gateway and its pins, while the gateway on the runner host cannot reach
that internal network at all. Wrapping the image with a stdio-to-TCP shim
would still need a command field and would still expose the shim to the
sandbox. So the change to `pkg/` is kept to one optional single-method
interface beside `Attacher`, which keeps its meaning.

`StdioService` has no mounts and no files: a helper never sees a host
path, so the runner's signing key and workspace cannot reach it. The
docker provider creates it from an env file that is deleted before the
container starts, attaches with `docker start -ai`, and runs it with a
read-only root, all
capabilities dropped, no-new-privileges, pid and memory limits, a tmpfs
`/tmp`, and no network, or, with `egress`, its own internal network and
egress proxy (never the sandbox's network). It is removed with the
sandbox.

**The agent reaches it through the MCP gateway.** The runner registers the
server on the task's gateway route like an http server; the gateway turns
each streamable HTTP POST into newline-delimited JSON-RPC on the helper's
stdin and answers with the matching responses from its stdout
(`pkg/mcp.StdioTransport`, ids rewritten so concurrent sessions cannot
collide; requests the server sends to the client are refused with
"method not found"; notifications are dropped). Tool pins, refused calls,
call counts and the `mcp_pin_mismatch` audit event apply unchanged. The
harness gets the gateway URL, as for http servers.

**A provider that cannot run helpers refuses the task.** When a task's
JobSpec names an image server and the sandbox does not implement
`StdioAttacher` (the process provider; external providers over gRPC,
ADR 0023), the task fails before the agent starts with `unsupported` and a
message naming the server, the image and the provider. The server does not
refuse at admission or run start: it does not know which runner, and so
which provider, will lease the task.

**Evidence.** The task attestation's `mcpServers[]` gains `source`: the
image for an image server, the URL for an http server. The AI inventory
reports it with the digest and the approvals.

`bloomery mcp pin --image <ref> [-- args]` runs the image locally with
docker or podman (no network; `--env-from NAME=ENV` passes a variable by
name, never its value on a command line) and prints its tool pins, as
`mcp pin <url>` does for http servers.

## Consequences

- A Skill can be published from a reviewed git commit or a registry, with
  the server, not a laptop, attesting where the bytes came from. The
  first apply of a new source does network I/O on the API path; it is
  bounded by a timeout and by the size limits.
- stdio MCP servers become supply-chain artifacts like skills: a pinned
  image, a reviewed spec, credentials only in the helper, every call
  through the gateway.
- `pkg/plugin/sandbox` gains an optional interface: DESIGN §23.1 and the
  sandbox conformance suite change with it. The gRPC adapter does not
  carry it, so external providers refuse image servers.
- Fields are added to `SkillSpec`, `McpServerSpec`, the JobSpec, the task
  predicate and two API messages; existing manifests stay valid.

## Alternatives considered

- **The CLI fetches and pushes.** Simplest, but the server would record a
  source it never saw, and every publisher would need registry and git
  credentials on their machine.
- **The runner fetches.** Rejected by ADR 0025: runners and sandboxes would
  need registry and git access, and each runner would fetch again.
- **Fetch inside admission.** Admission runs under the resource write lock;
  network I/O there would stall every apply.
- **Credentials named by the Skill.** A Skill could then send any server
  secret to any host. Binding credentials to hosts in server.yaml avoids
  that.
- **Run the stdio server inside the sandbox from an image layer.** The
  sandbox would need its credentials and egress, and its traffic would not
  pass the gateway.
- **Attach the helper to the sandbox's network and speak HTTP.** stdio
  servers do not speak HTTP, and the sandbox would reach the helper
  without the gateway's pins.
