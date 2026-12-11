# Security policy

## Reporting a vulnerability

Report vulnerabilities privately through
[GitHub security advisories](https://github.com/duongbinh2k1/bloomery/security/advisories/new).
Do not open a public issue or pull request.

Please include the version (`bloomery version`), what an attacker can do,
and the steps to reproduce. We aim to acknowledge a report within three
working days and to agree on a disclosure date with you once a fix is ready.

## Supported versions

Bloomery is pre-1.0. Security fixes go into the latest release only.

## Scope

Particularly in scope, because Bloomery's design depends on them:

- a sandboxed agent reaching the runner's signing key, credentials or the
  network outside its egress allowlist;
- forging or altering evidence, attestations or the audit chain;
- bypassing approval rules, separation of duties, policy or budgets;
- an MCP server or skill bundle running without the review it needs.

The threat model and the checks behind it are in the
[security review](docs/security-review.md).
