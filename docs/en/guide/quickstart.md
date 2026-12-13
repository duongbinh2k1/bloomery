# Quickstart

Run the reference workflow end to end on your machine in about ten minutes.
No container runtime, no cloud account and no model key are needed: the
demo uses an embedded PostgreSQL, a process sandbox and the scripted `mock`
agent.

## 1. Install (under a minute) or build (3–5 min)

You need git, and Python 3 for the demo project's tests.

**From a release** (Linux or macOS, amd64 or arm64; the web UI is
included). The script checks the archive against the release's
`SHA256SUMS` and installs into `~/.local/bin`:

```bash
curl -fsSL https://raw.githubusercontent.com/duongbinh2k1/bloomery/main/install.sh | sh
```

Set `BLOOMERY_VERSION=v0.1.0` for a given release or `BLOOMERY_INSTALL=DIR`
for another directory. To check the release signature as well, see
[Verify a release](operations.md#verify-a-release).

**From source**, with Go 1.26+:

```bash
git clone https://github.com/duongbinh2k1/bloomery.git
cd bloomery
make build            # → ./bin/bloomery
```

The web UI is optional for steps 2–3. To embed it, install Node 22+ and
pnpm first and run `make web build`.

The commands below use `./bin/bloomery`; with the release install, type
`bloomery`.

The first command that starts PostgreSQL downloads its binary once (about
10 MB) into `~/.embedded-postgres-go/`.

## 2. Run the demo (under a minute)

```bash
./bin/bloomery demo
```

This creates a throwaway installation in a temporary directory and drives
the whole reference flow (DESIGN §29):

1. **design** — an agent splits a request into two stories;
2. **check** — a gate checks the agent's output;
3. **review** — a human approves (the demo approves as `bob`);
4. **stories** — two agents implement the stories in parallel, each with
   the self-verification loop; story 0 fails its tests once and fixes them;
5. integration of both branches, then **test** — the project's test suite;
6. **ci** — the run waits for a `ci.pipeline.succeeded` signal;
7. **open-mr** — a merge request is opened.

It ends by verifying the run's signed evidence offline. Add `--keep` to
look at the repository and database afterwards, or `--node-budget 0.01` to
see a run blocked by its budget and unblocked by the project owner.

## 3. Drive it yourself

```bash
./bin/bloomery dev --demo
```

`dev` starts PostgreSQL (data in `./.bloomery/pg`), the server on
`http://127.0.0.1:8080` and one runner. `--demo` applies the demo project.
Users and their random tokens are in `./.bloomery/users.yaml`: `alice`
starts runs, `bob` reviews, `admin` owns the project.

In another terminal:

```bash
./bin/bloomery run start --project greet --workflow demo --as alice --watch
```

When the run reaches **review**, read the plan the agent wrote and approve
it as bob (in the UI, the Inbox item shows the plan):

```bash
./bin/bloomery inbox list --as bob
./bin/bloomery run artifact <run-id> <artifact-id> --as bob
./bin/bloomery inbox approve <run-id> review --as bob
```

When it waits on **ci**, play the CI system:

```bash
./bin/bloomery run signal <run-id> ci.pipeline.succeeded --as alice
```

With the UI built, open http://127.0.0.1:8080 and sign in with a token
from `users.yaml` to do the same from the browser.

## 4. Look at the evidence

```bash
./bin/bloomery evidence export <run-id> --as alice -o bundle.json
./bin/bloomery verify bundle.json
./bin/bloomery audit verify --as admin
```

Every task's result is an in-toto statement signed by the runner, outside
the sandbox; `verify` checks the chain from the run down to each commit.

## 5. Use the starter pack on your repository

The starter packs (see [Packs](packs.md#the-starter-pack)) give a project
seven processes: fix an issue, upgrade dependencies, refresh the docs,
migrate a framework, raise test coverage, fix a scanner finding and review
a merge request. To try it on a git
repository of your own, start a fresh installation in an empty directory
(`bloomery dev` keeps its data in `./.bloomery`, and the demo's organization
would clash with the example's):

```bash
mkdir try-starter && cd try-starter
cp -r /path/to/bloomery/examples/starters .
$EDITOR starters/my-project.yaml        # set repo.url to your repository
bloomery dev                            # one terminal
bloomery apply -f starters/ --as admin  # another, same directory
bloomery run start --project my-app --workflow fix-issue \
  --input title="Typo in README" --as alice --watch
```

Approve the review as bob (`inbox approve <run-id> review --as bob`); the
run then opens a merge request on a `bloomery/run-…` branch of your
repository. The `coder` profile uses the scripted `mock` agent, so the
change is a placeholder file. For real changes:

1. Set `harness: claude-code` (or a `cli` profile name such as `codex`,
   see [Using another agent CLI](plugins.md#using-another-agent-cli)) in
   the `coder` profile, and `verify.commands` in the project.
2. Run a runner that has that harness. For a first try, give it your
   provider key with `providerKey: {env: ANTHROPIC_API_KEY}` in
   runner.yaml (no spend cap while a task runs); for a team, put LiteLLM
   in front ([Operations](operations.md)).
3. With a GitHub or GitLab project, label an issue `bloomery` to start
   `fix-issue` from it ([Operations](operations.md#starting-runs-from-issues)).

For a whole flow with a real model first, `examples/real-run/` has a
business analyst, an architect and a developer (three agent tasks, a
person approving between each) build a small web app with Claude Code on
DeepSeek, in podman or docker sandboxes; its README has the steps and what
one run cost.

## Next

- [Writing workflows](workflows.md)
- [Policies](policies.md)
- [Packs](packs.md)
- [Plugins](plugins.md)
- [Operations](operations.md): a team installation with Docker Compose,
  backups, key rotation, revoking runners.
