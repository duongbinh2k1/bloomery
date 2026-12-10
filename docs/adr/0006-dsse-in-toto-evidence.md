# 0006 — DSSE and in-toto Statement v1 for evidence

- Status: Accepted
- Date: 2026-12-11

## Context
Bloomery must show, offline and to someone who does not trust its database,
what produced a change: which runner ran which JobSpec in what isolation,
which checks passed, who approved, and how that rolled up into the run's
outcome and merge request (DESIGN §19). The signing keys must never be
reachable from agent code.

## Decision
- Envelopes are DSSE (`payloadType application/vnd.in-toto+json`, signature
  over PAE), payloads in-toto Statement v1, three predicates: task (runner),
  node and run (server). `keyid` = sha256 of the PKIX public key.
  Ed25519 for the builtin file signer; ECDSA P-256 verifies too (KMS later).
- The chain links by `sha256` of the child envelope's payload, named in the
  parent's subjects (`attestation:task/<id>`, `attestation:node/<key>#<visit>`).
  Signatures are not part of the digest.
- Runners sign task attestations after the task, outside the sandbox (the
  key path is checked against every mount, test in `runner/`). The server
  rejects a completion without an attestation that its runner's registered
  key signed and that matches the lease and result, and stores it in the
  completion transaction.
- The server signs node and run attestations in the engine transaction that
  finishes the node or run (an `engine.Attester` hook), with the configured
  `signer` plugin; every key is kept in `server_keys`.
- Bundles (`bloomery.dev/evidence/v0.1`) carry the attestations with an
  unsigned locator and the keys. `pkg/evidence.Verify` checks signatures,
  signer roles, ids, the chain and optionally commits; errors are reported on
  the entry at fault and a damaged entry does not cascade to its neighbours,
  so a one-byte change points at exactly one envelope. Process-isolated task
  attestations are low-assurance.
- Audit checkpoints reuse the DSSE envelope with their own payload type.

## Consequences
- `bloomery verify bundle.json` needs nothing but the file (and `--trust` to
  pin keys); the server's `VerifyRun` gives the same report.
- Server-run actions (open-mr) have no task attestation; the merge request is
  a subject of the run attestation instead.
- Not yet: transparency log (Rekor), KMS/sigstore signers (v0.2), MR comment
  with the verification result (M7), evidence for CI results (M7).

## Alternatives considered
- JWS/COSE: no standard pre-authentication encoding for arbitrary payload
  types and less tooling around in-toto.
- Signing the database rows: verification would need the database.
- One signature over the whole run: loses who vouched for what, and runner
  keys could not be separated from the server key.
