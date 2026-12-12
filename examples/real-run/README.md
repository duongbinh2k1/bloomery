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
`maxTurns` low.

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
   R=.bloomery/real-run; ./bin/bloomery runner-token create --as admin --users-file $R/dev/users.yaml | awk '{print $1}' > $R/join-token && chmod 600 $R/join-token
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
far less for the same tokens. Put a LiteLLM gateway in front to have
Bloomery meter the real price and enforce budgets.

The run found three bugs in Bloomery, since fixed: a relative
`egressProxyBinary` could not be mounted, merge request comments named a
command that does not exist, and check output (`__pycache__`) was
committed with the agent's work (ADR 0065).
