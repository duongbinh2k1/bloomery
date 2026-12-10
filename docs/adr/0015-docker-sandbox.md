# 0015 — Docker sandbox provider

- Status: Accepted
- Date: 2026-12-11

## Context
DESIGN §13.2 lists the isolation the `docker` provider must give. Open
questions: Docker SDK or CLI, how to pass secrets in the environment, how to
stop a command on timeout (killing `docker exec` does not stop the process in
the container), how to write files under a read-only rootfs, and which user
to run as so the bind-mounted workspace stays writable.

## Decision
- Drive the CLI (`docker`, else `podman`; `binary` overrides). No SDK
  dependency, and podman works unchanged (developers on macOS often have
  podman machine rather than Docker Desktop).
- One container per sandbox: `run -d --init --read-only --cap-drop ALL
  --security-opt no-new-privileges --user <uid:gid> --network <net|none>
  --pids-limit 512 --ulimit nofile=4096 --tmpfs /tmp --tmpfs /home/sandbox
  [--memory --memory-swap --cpus --runtime --security-opt seccomp=…]`, then
  `exec` per command. The runtime's default seccomp profile applies unless
  one is configured. `Create` waits until the container accepts `exec`.
- The default user is the runner's own uid:gid (65532:65532 for a root
  runner), so files the agent writes in the workspace belong to the runner.
- Environment values go in a temporary 0600 `--env-file` deleted after the
  CLI reads it; the CLI process gets only the host variables it needs to find
  the daemon. Nothing from the host environment reaches the container.
- Each `exec` runs `sh -c 'echo $$ > /tmp/.bloomery/<n>.pid; exec "$@"'`.
  The exec'd process leads its own process group, so a timeout or cancel
  sends `kill -KILL -<pgid>` inside the container, then stops the CLI.
- `PutFiles`/`GetFiles` run `sh`/`cat` inside the container: paths resolve in
  the container's view, so they can reach only its mounts and tmpfs, never
  other host paths. Images must have a POSIX `sh`.
- A spec with a non-empty egress allowlist needs a `Networker` (the egress
  proxy, ADR 0016); without one `Create` fails rather than open the network.

## Consequences
- Conformance runs against docker/podman behind the `docker` build tag, plus a
  test that checks uid, read-only rootfs, capabilities, no-new-privileges and
  loopback-only networking from inside a container.
- Disk quotas (`diskMB`) are not enforced; tmpfs size is fixed per config.

## Alternatives considered
- Docker Engine SDK: a large dependency, and podman would need its own
  compatibility socket.
- `docker cp` for files: fails on a read-only rootfs and resolves host-side.
- `timeout(1)` around commands: not in every image and leaves children alive.
