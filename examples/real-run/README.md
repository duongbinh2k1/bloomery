# Real run: BA → SA → developer with a real agent

A full workflow with a real model, cheaply. Three agent tasks build a small
web app (`todo-web/`, an empty Python package), and a person approves or
rejects between each step:

```
analyze (BA)        → docs/requirements.md   → requirements-review (ProductOwner: alice)
design (SA)         → docs/design.md         → design-review (Architect: bob)
build (developer)   → app/, tests/ + verify  → code-review (Reviewer: bob)
test (script)       → open-mr
```

Each agent task runs Claude Code in a podman (or docker) container with
egress closed except to the model endpoint. The model is DeepSeek's
`deepseek-flash` through its Anthropic-format API. The `passthrough`
gateway uses the runner's own key, so this is for development only:
nothing caps spend while a task runs, which is why the profiles keep
`maxTurns` low. [Behind LiteLLM](#behind-litellm) each task gets its own
capped key instead and Bloomery meters what DeepSeek bills.

## What you need

- podman (or docker); on macOS a running `podman machine`.
- A DeepSeek API key.
- Run everything from the repository root after `make build`.

## Set it up

1. Build the sandbox image and a linux build of bloomery for the egress
   proxy, then pull the proxy's image:

   ```bash
   podman build -t localhost/bloomery-agent:dev -f examples/real-run/Containerfile .
   ```

   ```bash
   GOOS=linux CGO_ENABLED=0 go build -o .bloomery/real-run/bloomery-linux ./cmd/bloomery
   ```

   ```bash
   podman pull docker.io/library/busybox:1.37
   ```

2. Save the key where only the runner reads it (typed, not echoed;
   `.bloomery/` is gitignored). This is zsh; in bash use
   `read -rsp 'DeepSeek key: ' k`:

   ```bash
   read -rs "k?DeepSeek key: " && printf 'DEEPSEEK_API_KEY=%s\n' "$k" > .bloomery/deepseek.env && chmod 600 .bloomery/deepseek.env && unset k
   ```

3. Make the repository the agents work on, a bare copy of `todo-web/`:

   ```bash
   R=.bloomery/real-run; rm -rf $R/src $R/todo-web.git && cp -R examples/real-run/todo-web $R/src && git -C $R/src init -q -b main && git -C $R/src add -A && git -C $R/src commit -qm "Empty todo-web" && git clone -q --bare $R/src $R/todo-web.git
   ```

4. Start a server (no built-in runner) and apply the resources with the
   repository's path filled in:

   ```bash
   ./bin/bloomery dev --dir .bloomery/real-run/dev --runner=false
   ```

   ```bash
   R=.bloomery/real-run; sed "s|__REPO__|$PWD/$R/todo-web.git|" examples/real-run/resources.yaml > $R/resources.yaml && ./bin/bloomery apply -f $R/resources.yaml --as admin --users-file $R/dev/users.yaml
   ```

5. Register and start the runner:

   ```bash
   R=.bloomery/real-run; ./bin/bloomery runner-token create --as admin --users-file $R/dev/users.yaml | head -1 | cut -d' ' -f1 > $R/join-token && chmod 600 $R/join-token
   ```

   ```bash
   set -a && . ./.bloomery/deepseek.env && set +a && ./bin/bloomery runner --config examples/real-run/runner.yaml
   ```

## Run it

```bash
./bin/bloomery run start --workflow build-feature --project todo-web --as admin --users-file .bloomery/real-run/dev/users.yaml --input 'request=A small web page where a team keeps its todo list: add a todo, see the list, mark a todo done. Todos are kept while the server runs (no database needed).'
```

Read each document or diff on the run branch (`bloomery/run-<id>` in
`.bloomery/real-run/todo-web.git`), then decide as the role holder:

```bash
./bin/bloomery inbox approve <run-id> requirements-review --as alice --users-file .bloomery/real-run/dev/users.yaml
```

```bash
./bin/bloomery inbox reject <run-id> design-review --comment "Bind to 127.0.0.1 by default" --as bob --users-file .bloomery/real-run/dev/users.yaml
```

A rejection sends the comment back to the agent step before the review.
Alternatively, open http://127.0.0.1:8080, sign in with a token from
`.bloomery/real-run/dev/users.yaml`, and use the Inbox.

When the run succeeds, check its evidence offline:

```bash
./bin/bloomery evidence export <run-id> --as admin --users-file .bloomery/real-run/dev/users.yaml > bundle.json && ./bin/bloomery verify bundle.json
```

## What one run took (2026-12-13)

One rejection at the design review (bind to localhost) and one at the code
review (cap request bodies), both fixed by the agent on the next try:

- About 6 minutes, most of it waiting for a person; agent steps took 18 s
  to 70 s each.
- 1.61M input tokens (mostly cache hits, since Claude Code resends its
  context each turn) and 33k output tokens over five agent tasks.
- A working app: 659 lines of code and tests, 35 tests passing, a page
  that adds todos and marks them done.
- 19 signed attestations that `bloomery verify` accepts.

The cost the run reports (about $2.33) is Claude Code's own estimate at
Claude prices: with `passthrough` nothing else measures it. DeepSeek bills
far less for the same tokens; behind LiteLLM the same workflow cost $0.05
to $0.08 (below).

The run found two bugs in Bloomery, since fixed: a relative
`egressProxyBinary` could not be mounted, and merge request comments named
a command that does not exist. The agent also committed the
`__pycache__/` its own test runs left; the reviewer caught it. That led to
ADR 0065, which keeps the runner's checks from adding such files, and to
the `.gitignore` in `todo-web/`.

## Behind LiteLLM

The same workflow with the `litellm` gateway (DESIGN §16): the server asks
LiteLLM for one virtual key per agent task, capped at the node's remaining
budget and limited to `deepseek-flash`, and charges the task what LiteLLM
recorded. The runner holds no model key. `gateway/litellm.yaml` prices
`deepseek-flash` at DeepSeek's peak rates (see its header), so the figures
are an upper bound. LiteLLM records spend in batches, so a task's cost is
provisional for about two minutes after it ends, then settles to what
LiteLLM billed (ADR 0066).

Do steps 1 to 3 above first, then:

1. Make the gateway's secrets (random, kept in a file only you read):

   ```bash
   R=.bloomery/real-run; mkdir -p $R/gw && printf 'LITELLM_MASTER_KEY=sk-%s\nPOSTGRES_PASSWORD=%s\n' "$(openssl rand -hex 24)" "$(openssl rand -hex 16)" > $R/gateway.env && chmod 600 $R/gateway.env
   ```

2. Start Postgres (one database for Bloomery, one for LiteLLM) and
   LiteLLM, on a private network, listening on localhost only:

   ```bash
   podman network create rr-net
   ```

   ```bash
   set -a && . ./.bloomery/real-run/gateway.env && set +a && podman run -d --name rr-pg --network rr-net -p 127.0.0.1:55432:5432 -e POSTGRES_USER=bloomery -e POSTGRES_DB=bloomery -e POSTGRES_PASSWORD -v $PWD/deploy/compose/initdb.sql:/docker-entrypoint-initdb.d/initdb.sql:ro docker.io/library/postgres:17-alpine
   ```

   ```bash
   set -a && . ./.bloomery/real-run/gateway.env && . ./.bloomery/deepseek.env && set +a && podman run -d --name rr-litellm --network rr-net -p 127.0.0.1:4000:4000 -e LITELLM_MASTER_KEY -e DEEPSEEK_API_KEY -e DATABASE_URL="postgresql://bloomery:$POSTGRES_PASSWORD@rr-pg:5432/litellm" -v $PWD/examples/real-run/gateway/litellm.yaml:/etc/litellm/config.yaml:ro ghcr.io/berriai/litellm:main-stable --config /etc/litellm/config.yaml --port 4000
   ```

3. Migrate, make the users file, and start the server
   (`gateway/server.yaml`; the sandbox reaches LiteLLM at
   `host.containers.internal:4000`):

   ```bash
   R=.bloomery/real-run; set -a && . $R/gateway.env && set +a && export BLOOMERY_DATABASE_URL="postgres://bloomery:$POSTGRES_PASSWORD@127.0.0.1:55432/bloomery?sslmode=disable" && ./bin/bloomery migrate up && ./bin/bloomery users init --file $R/gw/users.yaml && ./bin/bloomery server --config examples/real-run/gateway/server.yaml
   ```

4. In another shell, apply the resources and start the runner
   (`gateway/runner.yaml`, no `providerKey`):

   ```bash
   R=.bloomery/real-run; ./bin/bloomery apply -f $R/resources.yaml --as admin --users-file $R/gw/users.yaml && ./bin/bloomery runner-token create --as admin --users-file $R/gw/users.yaml | head -1 | cut -d' ' -f1 > $R/gw/join-token && chmod 600 $R/gw/join-token
   ```

   ```bash
   ./bin/bloomery runner --config examples/real-run/gateway/runner.yaml
   ```

Start the run and review it as above, with
`--users-file .bloomery/real-run/gw/users.yaml`. LiteLLM's own figures,
to compare with `bloomery run get`, are in its spend logs:

```bash
set -a && . ./.bloomery/real-run/gateway.env && set +a && curl -s "http://127.0.0.1:4000/spend/logs?api_key=<key-id>" -H "Authorization: Bearer $LITELLM_MASTER_KEY"
```

where `<key-id>` is a task's `gateway_key_id`. Two runs on 2026-12-13:

| | approvals | Bloomery's cost | LiteLLM's spend logs |
|---|---|---|---|
| before ADR 0066 | one rejection | $0.062 | $0.081 |
| after ADR 0066 | none | $0.052 | $0.052 |

The first run showed the undercount ADR 0066 fixes: costs were read
before LiteLLM had written the last calls' spend. To stop, remove the
containers and the network:

```bash
podman rm -f rr-litellm rr-pg && podman network rm rr-net
```

## The starter pack

`starters/` runs the starter packs (`examples/starters/*-pack.yaml`, ADR
0075) with a real agent behind LiteLLM, on two small projects:

- `bookings` (Python, standard library) for `fix-issue`, `refresh-docs`
  and `review-mr`. It has two real bugs to file as issues: back-to-back
  bookings (10:00-11:00, then 11:00-12:00) are refused as a conflict, and
  a title with a comma shifts the CSV columns. `docs/usage.md` describes
  an older API (five statements are wrong), and `starters/mr/add-many.patch`
  is a merge request to review: `Schedule.add_many` promises all or none
  but adds bookings one by one, sorts the caller's list, and its test
  covers only the happy path.
- `ledger` (Go) for `upgrade-deps`, `raise-test-coverage`,
  `fix-scanner-finding` and `migrate-framework`. `settle.go` has no tests
  (the package is at 55.7%; the project's `coverage` check wants 85%),
  `cache.go` has a `go vet` copylocks finding (the project's `scan` check
  is `go vet ./...`), and the command logs with the standard `log`
  package, to move to `log/slog`. It depends on two internal modules,
  `example.com/money` and `example.com/textfmt`, served by a module proxy
  that `starters/goproxy/build.sh` builds as static files. The proxy has
  `money` v1.3.0 (fixes the sign of amounts between -1 and 0, which
  `ledger` works around), `textfmt` v1.1.0 and `textfmt/v2` v2.0.0 (an
  API break; its CHANGELOG explains the migration).

The sandbox reaches the gateway and, for `ledger` only, the module proxy
(the runner's `registry` egress name); nothing on the internet.

Do steps 1 and 2 of the top section and step 1 of
[Behind LiteLLM](#behind-litellm) (with `R=.bloomery/real-run/starters`
and `gateway.env` there), then:

1. Build the sandbox image with Go (`GO_IMAGE` is any image with a Go
   toolchain in `/usr/local/go`, the official one by default):

   ```bash
   podman build -t localhost/bloomery-agent-go:dev -f examples/real-run/starters/Containerfile.golang .
   ```

2. Build and serve the module proxy, and start Postgres and LiteLLM as
   in Behind LiteLLM, on their own network and ports:

   ```bash
   S=.bloomery/real-run/starters; sh examples/real-run/starters/goproxy/build.sh $S/goproxy && podman network create st-net && podman run -d --name st-goproxy --network st-net -p 127.0.0.1:3002:8080 -v $PWD/$S/goproxy:/www:ro docker.io/library/busybox:1.37 httpd -f -p 8080 -h /www
   ```

   ```bash
   set -a && . ./.bloomery/real-run/starters/gateway.env && set +a && podman run -d --name st-pg --network st-net -p 127.0.0.1:55433:5432 -e POSTGRES_USER=bloomery -e POSTGRES_DB=bloomery -e POSTGRES_PASSWORD -v $PWD/deploy/compose/initdb.sql:/docker-entrypoint-initdb.d/initdb.sql:ro docker.io/library/postgres:17-alpine
   ```

   ```bash
   set -a && . ./.bloomery/real-run/starters/gateway.env && . ./.bloomery/deepseek.env && set +a && podman run -d --name st-litellm --network st-net -p 127.0.0.1:4002:4000 -e LITELLM_MASTER_KEY -e DEEPSEEK_API_KEY -e DATABASE_URL="postgresql://bloomery:$POSTGRES_PASSWORD@st-pg:5432/litellm" -v $PWD/examples/real-run/gateway/litellm.yaml:/etc/litellm/config.yaml:ro ghcr.io/berriai/litellm:main-stable --config /etc/litellm/config.yaml --port 4000
   ```

3. Make the two repositories (bare copies of `bookings/` and `ledger/`),
   with the merge request to review on `bookings` (branch `add-many`,
   recorded as merge request 1 of the `local` SCM):

   ```bash
   S=.bloomery/real-run/starters; for p in bookings ledger; do rm -rf $S/src-$p $S/$p.git && cp -R examples/real-run/starters/$p $S/src-$p && git -C $S/src-$p init -q -b main && git -C $S/src-$p add -A && git -C $S/src-$p commit -qm "Initial $p" && git clone -q --bare $S/src-$p $S/$p.git; done
   ```

   ```bash
   S=.bloomery/real-run/starters; git -C $S/src-bookings checkout -q -b add-many && git -C $S/src-bookings apply $PWD/examples/real-run/starters/mr/add-many.patch && git -C $S/src-bookings commit -qam "Add Schedule.add_many for recurring meetings" && git -C $S/src-bookings checkout -q main && git -C $S/src-bookings push -q $PWD/$S/bookings.git add-many && mkdir -p $S/bookings.git/bloomery/merge-requests && printf '{"number":1,"idempotencyKey":"manual-1","sourceBranch":"add-many","targetBranch":"main","title":"Add Schedule.add_many for recurring meetings","createdAt":"2026-12-13T00:00:00Z"}\n' > $S/bookings.git/bloomery/merge-requests/1.json
   ```

4. Migrate, make the users file and start the server
   (`starters/server.yaml`, port 8082):

   ```bash
   S=.bloomery/real-run/starters; set -a && . $S/gateway.env && set +a && export BLOOMERY_DATABASE_URL="postgres://bloomery:$POSTGRES_PASSWORD@127.0.0.1:55433/bloomery?sslmode=disable" && ./bin/bloomery migrate up && ./bin/bloomery users init --file $S/users.yaml && ./bin/bloomery server --config examples/real-run/starters/server.yaml
   ```

5. In another shell, apply the packs and the projects, and start the
   runner (`starters/runner.yaml`):

   ```bash
   S=.bloomery/real-run/starters; export BLOOMERY_SERVER=http://127.0.0.1:8082; sed "s|__BOOKINGS__|$PWD/$S/bookings.git|; s|__LEDGER__|$PWD/$S/ledger.git|" examples/real-run/starters/resources.yaml > $S/resources.yaml && ./bin/bloomery apply -f examples/starters/starter-pack.yaml -f examples/starters/quality-pack.yaml -f examples/starters/review-pack.yaml -f $S/resources.yaml --as admin --users-file $S/users.yaml && ./bin/bloomery runner-token create --as admin --users-file $S/users.yaml | head -1 | cut -d' ' -f1 > $S/join-token && chmod 600 $S/join-token
   ```

   ```bash
   BLOOMERY_SERVER=http://127.0.0.1:8082 ./bin/bloomery runner --config examples/real-run/starters/runner.yaml
   ```

File an issue as Dev (alice), then approve as Reviewer (bob):

```bash
./bin/bloomery run start --workflow fix-issue --project bookings --as alice --users-file .bloomery/real-run/starters/users.yaml --input 'title=Back-to-back bookings are refused as a conflict' --input 'details=Oak is booked 10:00-11:00. Booking Oak for 11:00-12:00 raises Conflict, but the room is free from 11:00. Bookings that only touch at their ends should both be accepted; overlapping ones must still be refused.'
```

```bash
./bin/bloomery run start --workflow upgrade-deps --project ledger --as alice --users-file .bloomery/real-run/starters/users.yaml
```

The other five, each approved by bob the same way (`migrate-framework`
also waits at `approve-plan`; `review-mr` waits at `confirm` and bob both
starts and confirms it):

```bash
U="--users-file .bloomery/real-run/starters/users.yaml"
./bin/bloomery run start --workflow raise-test-coverage --project ledger --as alice $U --input 'target=settle.go (Settle and Transfer)'
./bin/bloomery run start --workflow fix-scanner-finding --project ledger --as alice $U --input 'title=Fix copylocks finding in Cache.Balance' --input 'finding=go vet (copylocks), reported by the scan check: {"example.com/ledger": {"copylocks": [{"posn": "cache.go:23:9", "message": "Balance passes lock by value: example.com/ledger.Cache contains sync.Mutex"}]}}'
./bin/bloomery run start --workflow refresh-docs --project bookings --as alice $U
./bin/bloomery run start --workflow migrate-framework --project ledger --as alice $U --input 'from=the standard log package' --input 'to=log/slog' --input 'details=Use a text handler on standard error; -v turns on debug records. Keep the exit status and what goes to standard output unchanged.'
./bin/bloomery run start --workflow review-mr --project bookings --as bob $U --input mergeRequest=1 --input 'title=Add Schedule.add_many for recurring meetings' --input "diff=$(git -C .bloomery/real-run/starters/src-bookings diff main...add-many)"
```

What the runs took on 2026-12-13 (costs as LiteLLM settled them; every
agent task passed the project's checks on its first round):

| run | review | agent tasks | cost |
|---|---|---|---|
| `fix-issue`: back-to-back bookings | approved | 1 | $0.012 |
| `fix-issue`: comma in a CSV title | one rejection | 2 | $0.026 |
| `upgrade-deps` (pack 1.0.0) | one rejection | 2 | $0.043 |
| `upgrade-deps` (pack 1.0.1) | approved | 1 | $0.027 |

- The `<=` in `Booking.overlaps` became `<`, with a test in each test
  module the issue touched. The CSV export moved to the `csv` module,
  with tests for commas, quotes and a round trip. The reviewer asked for
  a title with a line break and a docstring that no longer said "one
  line per booking"; the second task did both.
- `upgrade-deps` with pack 1.0.0 upgraded `money` to v1.3.0 (and removed
  `ledger`'s workaround for the sign bug it fixes) and `textfmt` to
  v1.1.0, but missed `textfmt/v2`: `go list -m -u` does not report a new
  module path. After the reviewer pointed at it, the second task migrated
  `report.go` to the v2 API following its CHANGELOG. Pack 1.0.1 asks for
  majors published under a new name, and found `textfmt/v2` without
  being told.

The new workflows on 2026-12-13 (packs `starter` 1.1.0, `starter-quality`
and `starter-review` 1.0.0; tokens and cost per agent task from LiteLLM's
spend logs, most input tokens cached; every agent task passed its checks
on the first round):

| run | review | agent tasks | tokens in / out | cost |
|---|---|---|---|---|
| `raise-test-coverage` | approved | 1 (76 s) | 612k / 15k | $0.032 |
| `fix-scanner-finding` | approved | 1 (47 s) | 394k / 6k | $0.018 |
| `refresh-docs` | approved | 1 (35 s) | 401k / 6k | $0.019 |
| `migrate-framework` (before the prompt fix) | plan approved, one rejection | 3 | 1.64M / 35k | $0.082 |
| `migrate-framework` | plan and change approved | 2 (137 s + 62 s) | 1.83M / 40k | $0.082 |
| `review-mr` | confirmed | 1 (41 s) | 172k / 7k | $0.019 |

- `raise-test-coverage` wrote `settle_test.go` only (the gate sent it to
  `review`): the sample ledger, empty and zero-balance ledgers, both signs
  of an unbalanced total, ties, largest-first ordering and the n-1 bound.
  Coverage went from 55.7% to 88.6%. It found that the error message
  inherits money v1.2.0's sign bug and left a skipped test that shows it,
  as the prompt asks.
- `fix-scanner-finding` changed the receiver of `Cache.Balance` to a
  pointer and added a test that holds the mutex and checks `Balance` waits
  for it (it hangs, so fails, without the fix).
- `refresh-docs` fixed all five stale statements in `docs/usage.md`
  (`add` raises `Conflict`, `minutes` not `duration`, `cancel` not
  `remove`, `free_slots` arguments and result, no `header` argument) and
  touched nothing else.
- `migrate-framework` planned three to five steps (scope by line,
  behaviour changes on standard error, risks such as exit status), and the
  build moved `cmd/ledger` to `log/slog` with a test that runs the built
  command. The first run also fixed the unrelated `go vet` finding in
  `cache.go`, because the project's AGENTS.md says vet must pass; the
  reviewer rejected that, and the second task reverted it. The prompt now
  says to leave problems outside the plan and list them under Risks; the
  next run did, unprompted.
- `review-mr` found the three planted problems (a blocker: a conflict
  mid-batch leaves earlier bookings added; a mutated argument; a test that
  never checks all-or-none) and its comment was posted on merge request 1.
  A first run failed with `protected_path_modified`: the pack protected
  `**/*.md`, which matches the `CLAUDE.md` the claude-code harness writes
  under `.bloomery/harness`. The runner now skips the files it never
  commits, and `starter-review` 1.0.1 protects `**`.

### Hitting the budget ceiling

To see a node run out of budget and carry on once its ceiling is raised
(ADR 0073), give a project a node ceiling below what one task costs: a
Policy with `defaults: {budget: {nodeUsdMax: 0.004}}` at the project's
scope (the unit's `mandatory` $0.50 still bounds a raise). Claude Code's
first call costs about $0.007 here, so LiteLLM refuses the second and
the node blocks:

```
upgrade  1  agent  blocked  budget exhausted (the model gateway refused a call): node spent $0.00 of $0.0040, run spent $0.00
```

The recorded spend is still $0.00 because LiteLLM's figure settles about
two minutes later (ADR 0066). The run stays `running` and the project
owner sees it in `bloomery inbox list`. Raise the ceiling and the node
runs again as a new attempt:

```bash
./bin/bloomery inbox raise-budget <run-id> --node upgrade --usd 0.30 --as admin --users-file .bloomery/real-run/starters/users.yaml
```

On 2026-12-13, attempt 1 was refused after 8 seconds ($0.0075). Attempt 2
did the whole upgrade, `textfmt/v2` included, in 56 seconds ($0.027), and
the run succeeded after review. Before ADR 0073 the same run failed with
`harness exited with 1`.

## Other agent CLIs

The `cli` harness profiles in `examples/harnesses/` (Codex, Gemini CLI,
OpenCode, Aider; ADR 0030, ADR 0072) run behind the same LiteLLM gateway.
`cli/resources.yaml` has one workflow per CLI, each a single agent task
on `todo-web` (write `app/greeting.py` and its test, pass the project's
tests), and `cli/runner.yaml` the four profiles. These CLIs speak OpenAI's
or Gemini's API, so they use `deepseek-flash-openai`, the OpenAI-route
model in `gateway/litellm.yaml` (see its comment for why).

The image also has goose and GitHub Copilot CLI for their profiles
(`examples/harnesses/goose.yaml`, `copilot.yaml`). Those two were checked
with the `realagent` tests of `plugins/harness-cli` run inside the image
against this gateway (a short task, and the refusal of a key capped at
$0), not with a workflow here.

Set up [Behind LiteLLM](#behind-litellm) first (steps 1 to 3 of the top
section, then its steps 1 to 3), then:

1. Build the sandbox image with the CLIs, at the versions the
   profiles were checked against:

   ```bash
   podman build -t localhost/bloomery-agent-cli:dev -f examples/real-run/Containerfile.cli .
   ```

2. Apply the resources and start the runner (it reuses the join token of
   the LiteLLM runner):

   ```bash
   R=.bloomery/real-run; sed "s|__REPO__|$PWD/$R/todo-web.git|" examples/real-run/cli/resources.yaml > $R/cli-resources.yaml && ./bin/bloomery apply -f $R/cli-resources.yaml --as admin --users-file $R/gw/users.yaml
   ```

   ```bash
   ./bin/bloomery runner --config examples/real-run/cli/runner.yaml
   ```

3. Run one CLI (`greet-codex`, `greet-gemini`, `greet-opencode` or
   `greet-aider`) and look at the commit on its run branch:

   ```bash
   ./bin/bloomery run start --workflow greet-opencode --project todo-cli --as admin --users-file .bloomery/real-run/gw/users.yaml
   ```

What the runs took on 2026-12-13 (one task each, checks passed on the
first round, costs as LiteLLM settled them):

| CLI | tokens in / out | cost | result |
|---|---|---|---|
| Codex 0.177.4 | 36k-46k / 0.9k-1.3k | $0.002 | commit on the run branch |
| OpenCode 1.19.6 | 39k-41k / 0.4k | $0.003 | commit on the run branch |
| Aider 0.86.2 | not reported (text output) | $0.0003 | commit on the run branch |
| Gemini CLI 0.73.0 | 11k / 0.06k | $0.003 | failed after the first tool call |

Gemini CLI fails here because DeepSeek's thinking mode wants its reasoning
sent back after a tool call, and LiteLLM's Gemini endpoint neither does
that nor applies the setting that turns thinking off. With a model that
has no such requirement (or Google's endpoint) the profile runs; the
harness guide (Plugins, "The shipped profiles") has each CLI's
requirements. The egress proxy's log showed each sandbox reaching the
gateway only; the CLIs' own update checks and telemetry were denied.

## Open-source projects

`oss/` runs the starter pack (ADR 0075) on two real open-source
repositories behind LiteLLM, at pinned commits:

- [python-tabulate](https://github.com/astanin/python-tabulate) at
  `268615a5c27dc40e5c22454c07b44d5c50410da0` for `fix-issue`, with its open
  issue [#354](https://github.com/astanin/python-tabulate/issues/354)
  (`maxcolwidths` is exceeded by header padding). Checks: the project's
  pytest suite, run by the image `oss/Containerfile` builds on the default
  one. Its sandbox reaches the gateway only.
- [wade](https://github.com/kbrsh/wade) at
  `3781faac4c625b351beac7959f891b260433ad35` for `upgrade-deps`: it builds
  and tests with gulp 3, which does not run on Node 22. Its sandbox also
  reaches the npm registry (the runner's `registry` egress name), allowed
  by the unit's policy and denied to tabulate by its project's.

Do step 1 of [Behind LiteLLM](#behind-litellm) with
`R=.bloomery/real-run/oss` and `gateway.env` there, then:

1. Clone the two repositories at their commits and make bare copies:

   ```bash
   O=.bloomery/real-run/oss; git clone -q https://github.com/astanin/python-tabulate $O/src-tabulate && git -C $O/src-tabulate checkout -q 268615a5c27dc40e5c22454c07b44d5c50410da0 && git -C $O/src-tabulate branch -f master HEAD && git clone -q https://github.com/kbrsh/wade $O/src-wade && git -C $O/src-wade checkout -q 3781faac4c625b351beac7959f891b260433ad35 && git -C $O/src-wade branch -f master HEAD && git clone -q --bare -b master $O/src-tabulate $O/tabulate.git && git clone -q --bare -b master $O/src-wade $O/wade.git
   ```

2. Build the sandbox image with pytest:

   ```bash
   podman build -t localhost/bloomery-agent-oss:dev -f examples/real-run/oss/Containerfile .
   ```

3. Start Postgres and LiteLLM as in Behind LiteLLM, on their own network
   and ports:

   ```bash
   podman network create oss-net
   ```

   ```bash
   set -a && . ./.bloomery/real-run/oss/gateway.env && set +a && podman run -d --name oss-pg --network oss-net -p 127.0.0.1:55434:5432 -e POSTGRES_USER=bloomery -e POSTGRES_DB=bloomery -e POSTGRES_PASSWORD -v $PWD/deploy/compose/initdb.sql:/docker-entrypoint-initdb.d/initdb.sql:ro docker.io/library/postgres:17-alpine
   ```

   ```bash
   set -a && . ./.bloomery/real-run/oss/gateway.env && . ./.bloomery/deepseek.env && set +a && podman run -d --name oss-litellm --network oss-net -p 127.0.0.1:4003:4000 -e LITELLM_MASTER_KEY -e DEEPSEEK_API_KEY -e LOCAL_MODEL_URL -e LOCAL_MODEL_KEY -e DATABASE_URL="postgresql://bloomery:$POSTGRES_PASSWORD@oss-pg:5432/litellm" -v $PWD/examples/real-run/gateway/litellm.yaml:/etc/litellm/config.yaml:ro ghcr.io/berriai/litellm:main-stable --config /etc/litellm/config.yaml --port 4000
   ```

4. Migrate, make the users file and start the server
   (`oss/server.yaml`, port 8083):

   ```bash
   O=.bloomery/real-run/oss; set -a && . $O/gateway.env && set +a && export BLOOMERY_DATABASE_URL="postgres://bloomery:$POSTGRES_PASSWORD@127.0.0.1:55434/bloomery?sslmode=disable" && ./bin/bloomery migrate up && ./bin/bloomery users init --file $O/users.yaml && ./bin/bloomery server --config examples/real-run/oss/server.yaml
   ```

5. In another shell, apply the pack and the projects, and start the
   runner (`oss/runner.yaml`):

   ```bash
   O=.bloomery/real-run/oss; export BLOOMERY_SERVER=http://127.0.0.1:8083; sed "s|__TABULATE__|$PWD/$O/tabulate.git|; s|__WADE__|$PWD/$O/wade.git|" examples/real-run/oss/resources.yaml > $O/resources.yaml && ./bin/bloomery apply -f examples/starters/starter-pack.yaml -f $O/resources.yaml --as admin --users-file $O/users.yaml && ./bin/bloomery runner-token create --as admin --users-file $O/users.yaml | head -1 | cut -d' ' -f1 > $O/join-token && chmod 600 $O/join-token
   ```

   ```bash
   BLOOMERY_SERVER=http://127.0.0.1:8083 ./bin/bloomery runner --config examples/real-run/oss/runner.yaml
   ```

File the issue as Dev (alice) and review as Reviewer (bob); start the
upgrade the same way:

```bash
./bin/bloomery run start --workflow fix-issue --project tabulate --as alice --users-file .bloomery/real-run/oss/users.yaml --server http://127.0.0.1:8083 --input 'title=maxcolwidths is not respected: extra whitespace is added' --input 'details=With maxcolwidths, cells are wrapped at the requested width, but the column can still come out wider than the maximum. For example, tabulate([["foo"],["bar"]], headers="firstrow", tablefmt="grid", maxcolwidths=3) prints a column 5 characters wide ("| foo   |"). The extra width comes from the header padding. A column given a maximum width should be no wider than that maximum (plus the margins of the format).'
```

```bash
./bin/bloomery run start --workflow upgrade-deps --project wade --as alice --users-file .bloomery/real-run/oss/users.yaml --server http://127.0.0.1:8083
```

What the runs on 2026-12-15 found (DeepSeek, `deepseek-flash`):

- **tabulate:** the first run failed before its checks: staging used
  `:(exclude)` pathspecs for the runner's own files, and git refuses
  them when `.gitignore` ignores the path (tabulate's `.*`). Fixed by
  ADR 0078. The next run fixed the issue with all 324 tests passing and
  no fix round ($0.04), after the unit's `maxTurns` was raised from 40 to
  100. bob rejected it for a missing CHANGELOG entry; the second round
  stopped when DeepSeek answered HTTP 402 (the account was out of
  credit), which the run reported as `harness_failed`.
- **wade:** the agent moved to gulp 5 and its 16 tests passed, but the
  secret scan failed the task twice. First the agent left `node_modules`
  behind (no `.gitignore`), now addressed by the system prompt (ADR 0078);
  the rerun left none. Then one line of `package-lock.json`,
  `"parse-passwd": "^1.0.0"`, was taken for a password; the runner now
  backports Betterleaks' fix (ADR 0032). The run after both fixes is still
  to do.

### Local models

The same setup can use a model on your own GPU: `gateway/litellm.yaml`
has `local-coder`, a model served by llama.cpp's `llama-server`
(OpenAI-compatible) at `LOCAL_MODEL_URL` with the key `LOCAL_MODEL_KEY`
(both in `gateway.env`). Nothing in Bloomery changes; the gateway is the
boundary, and the nominal prices in `litellm.yaml` keep task budgets
working. On the GPU machine (here an RTX 5060 Ti with 16 GB, Docker with
the NVIDIA runtime; the model from
[ggml-org/gpt-oss-20b-GGUF](https://huggingface.co/ggml-org/gpt-oss-20b-GGUF)
in `$MODELS`, a random key in `$KEYFILE`, the address LiteLLM reaches it
at in `$ADDR`):

```bash
docker run -d --name llama --gpus all -v $MODELS:/models:ro -v $KEYFILE:/run/llama-key:ro -p $ADDR:11434:8080 ghcr.io/ggml-org/llama.cpp:server-cuda -m /models/gpt-oss-20b-MXFP4.gguf --alias local-coder --jinja -ngl 999 -c 131072 -fa on -ctk q8_0 -ctv q8_0 -np 1 --api-key-file /run/llama-key --host 0.0.0.0 --port 8080
```

Then point the unit and Claude Code's background models at it, and run
the runner with that configuration:

```bash
O=.bloomery/real-run/oss; sed 's/deepseek-flash/local-coder/' $O/resources.yaml > $O/resources-local.yaml && sed 's/deepseek-flash/local-coder/' examples/real-run/oss/runner.yaml > $O/runner-local.yaml && ./bin/bloomery apply -f $O/resources-local.yaml --as admin --users-file $O/users.yaml --server http://127.0.0.1:8083
```

On 2026-12-16 gpt-oss-20b generated about 88 tokens/s and read prompts at
about 2,200 tokens/s, with llama.cpp's prompt cache, and called Claude
Code's tools correctly. Two things to know:

- LiteLLM must route the model as `hosted_vllm/`. As `openai/`, it sends
  a conversation that holds a thinking block to `/v1/responses`, and
  llama-server refuses the reasoning item there
  (`item['content'] is not an array`); Claude Code's second call failed.
- No wade run finished: one was killed (exit 137) after about 70 model
  calls with the host awake and no OOM recorded, and the next lost its
  lease when the laptop running the server slept. The engine requeued
  and cancelled as designed. Keep the host awake for these runs.

To stop, remove the containers and the network:

```bash
podman rm -f oss-litellm oss-pg && podman network rm oss-net
```
