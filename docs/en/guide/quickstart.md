# Quickstart

Run the reference workflow end to end on your machine in about ten minutes.
No container runtime, no cloud account and no model key are needed: the
demo uses an embedded PostgreSQL, a process sandbox and the scripted `mock`
agent.

## 1. Build (3–5 min)

You need Go 1.26+ and git. Python 3 runs the demo project's tests.

```bash
git clone https://github.com/duongbinh2k1/bloomery.git
cd bloomery
make build            # → ./bin/bloomery
```

The web UI is optional for steps 2–3. To embed it, install Node 22+ and
pnpm first and run `make web build`.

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

When the run reaches **review**, approve it as bob:

```bash
./bin/bloomery inbox list --as bob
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

## Next

- [Writing workflows](workflows.md)
- [Policies](policies.md)
- [Packs](packs.md)
- [Plugins](plugins.md)
- [Operations](operations.md): a team installation with Docker Compose,
  backups, key rotation, revoking runners.
