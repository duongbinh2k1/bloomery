# 0016 — Egress proxy as a per-sandbox sidecar

- Status: Accepted
- Date: 2026-12-11

## Context
DESIGN §13.3 puts each sandbox behind a CONNECT proxy with a host:port
allowlist, "in the runner (or a sidecar container)", with all other traffic
blocked at the network layer. A proxy inside the runner process is not
reachable from a Docker `--internal` network (and not at all from a podman
machine VM on macOS), and opening a route from the sandbox to the host would
defeat the isolation.

## Decision
- The proxy is Go code in `pkg/egress` (allowlist parsing and matching,
  CONNECT tunnels, plain-HTTP forwarding, `/healthz`), run as the hidden
  command `bloomery egress-proxy --listen :3128 --allow a,b`.
- Per sandbox, the docker provider creates an `--internal` network
  `bloomery-sb-<id>` and a sidecar `bloomery-egress-<id>` locked down like a
  sandbox (read-only, non-root, cap-drop ALL, no-new-privileges, 128 MiB). The
  sidecar is created on the shared, non-internal network `bloomery-egress`
  (created on first use; it gives the proxy upstream DNS), then connected to
  the internal network with alias `egress`, then started. The sandbox joins
  only the internal network and gets `HTTP_PROXY`/`HTTPS_PROXY` (both cases)
  pointing at `http://egress:3128`, `NO_PROXY=localhost,127.0.0.1`.
- The sidecar runs a linux build of bloomery mounted read-only
  (`egressProxyBinary`; default: the runner's own executable on linux), on any
  image with `wget` for the readiness probe (default alpine). No Bloomery image
  has to be published or pulled.
- Allowlist entries: `host`, `host:port`, `*.domain[:port]`, `[v6]:port`;
  default port 443. Wildcards match subdomains only. IP literals match only
  when listed. Everything else gets 403 (CONNECT and HTTP alike); the
  forwarding transport's dialer re-checks every connection.
- Special names (`gateway`, `git`, `registry`) are resolved by the runner from
  `egressNames` in runner.yaml; `git` defaults to the repository URL's host.
  A special name with no address is dropped and noted in the task log.
- The proxy logs destination host:port and method only, never content.

## Consequences
- DoD test (`plugins/sandbox-docker`, tag `docker`): from inside a sandbox,
  `curl https://example.com` gets 403 from the proxy, direct connections have
  no route, and an allowlisted fake gateway on the outbound network answers.
- Each sandbox with egress costs one extra container and network.
- Not covered: non-HTTP protocols (raw TCP such as SSH to `git`) unless the
  tool speaks HTTP CONNECT; per-request auditing at the gateway is M6.

## Alternatives considered
- Proxy in the runner process: unreachable from an internal network.
- A third-party proxy image (squid, tinyproxy): an extra image to trust and
  pin, and allowlist semantics we do not control or test.
- iptables rules on the host: needs root and differs per runtime.
