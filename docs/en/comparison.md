# How Bloomery compares

Bloomery is not a coding agent. It is the control plane around agents: it
decides which step runs next, where it runs, with which limits, who has to
approve it, and what evidence is kept. It runs the agent you already use.

Tools in this space change every month, so this page compares categories,
not feature lists. It describes them as of December 2026; check each
product's own documentation before deciding, and open an issue if
something here is out of date.

## Agent CLIs

Claude Code, Codex CLI, Gemini CLI, OpenCode, Aider and others write the
code. Bloomery does not compete with them: each one is a **harness** that
Bloomery starts inside a sandbox for one task ([Plugins](guide/plugins.md)).

Use an agent CLI on its own when one developer drives it interactively.
Add Bloomery when the same work has to follow a defined process across a
team: several steps, checks between them, people who approve, a spending
limit, and a record you can show later.

## Hosted coding agents

Services such as GitHub Copilot's coding agent, OpenAI Codex in the cloud
or Devin take an issue and return a pull request, running on the vendor's
infrastructure.

| | Hosted coding agent | Bloomery |
|---|---|---|
| Where code and credentials are | The vendor's environment | Your runners and sandboxes |
| Which agent and model | The vendor's | Any harness, any model behind your gateway |
| Shape of the work | One task, one pull request | A workflow graph: agents, gates, reviews, foreach, CI waits |
| Who sets the limits | Per-product settings | Layered policy from organization down to node |
| Evidence | The vendor's logs | Signed in-toto attestations and a hash-chained audit log you verify yourself |

A hosted agent is the better choice when your code already lives on that
platform, its defaults suit you, and you do not want to operate anything.

## Platform-native agent governance

GitLab Duo Agent Platform and GitHub Agent HQ bring agents, and controls
over them, into the platform that already hosts your code. If all your
code lives on one of them and its controls are enough for you, start
there.

Bloomery fits when:

- your code lives on several Git hosts, or on one you run yourself;
- you want one policy that each team can tighten, checked when it is
  applied ([Policies](guide/policies.md));
- you want evidence signed on your own runners that you can verify
  without the vendor;
- your teams use any agent CLI and any model behind your own gateway.

The two can also work together: Bloomery opens merge requests on the
platform and waits for its CI like any other change.

## Agent platforms

OpenHands and similar open platforms provide an agent and a runtime to run
it at scale. They focus on what the agent can do. Bloomery focuses on the
process the agent works inside, and treats the agent as replaceable. The
two can meet: an agent that has a command-line mode can run as a Bloomery
harness through the declarative `cli` harness (ADR 0030).

## Workflow engines and CI

GitHub Actions, GitLab CI, Temporal or Argo can call an agent in one step.
You then have to build the rest yourself:

- policy that a project can tighten but never loosen, checked when it is
  applied ([Policies](guide/policies.md));
- a capped model key per task and a run that pauses at its budget;
- a sandbox whose network allowlist comes from that policy;
- runner-signed evidence that binds the result to the exact task spec;
- human review with an inbox, and Skills and MCP tools that someone other
  than their author approved.

Bloomery keeps your CI: a `wait` node pauses the run until CI reports, and
the merge request goes through your usual pipeline.

## When not to use Bloomery

- One developer with one agent and no need for approvals or a record:
  run the agent CLI directly.
- You want a fully managed service: Bloomery is self-hosted.
- You need it in production today: it is v0.1, alpha. High availability,
  Kubernetes and microVM sandboxes are still on the backlog.
