# 0033 — Redacting secrets from task logs and verify reports

- Status: Accepted
- Date: 2026-12-12

## Context

ADR 0032 stops a secret from reaching the run branch, but two other
streams leave the runner with whatever the sandbox printed:

- Task logs: agent output, check output and sandbox setup output, sent to
  the server with StreamLogs, stored, and shown in the UI and CLI to
  everyone who can read the run.
- The verify report artifact: the tail of each check's output. It is
  stored, signed into evidence and kept for the retention period.

A test that prints an environment variable, a failing request that echoes
its auth header, or an agent that reads a `.env` file all put a credential
there. CLAUDE.md already requires that logs never carry credentials; that
rule held for what the runner itself logs, not for what the sandbox
prints.

## Decision

The runner cuts secrets out of both streams before they leave it, with
the same detector as ADR 0032 (Betterleaks default rules).

### Task logs

- The log shipper cuts output at line ends. A line still missing its end
  is held for up to two flushes (about a second), so a secret written in
  one write is never split across batches the detector sees separately.
  A line longer than one chunk (16 KiB) is sent in pieces.
- Each batch is scanned before StreamLogs. Every secret value found is
  replaced in the batch with `[REDACTED]`, longest first. Matches shorter
  than 8 characters are left alone so a loose rule cannot blank out
  common words.
- If the detector fails, the batch is replaced with
  `[withheld: secret redaction failed]` and a warning is logged without
  the content. Logs are best effort already; sending them unchecked is
  not.

### Verify report

Before upload, each check's output in a copy of the report is redacted the
same way. The agent's fix rounds keep the full output: it never left the
sandbox. The uploaded, redacted report is the one whose digest the
attestation records.

## Consequences

- Secrets the sandbox prints no longer reach the server's database, the
  UI or the evidence store.
- Output shows up to about a second later when a program writes without
  line ends, such as progress bars.
- Not covered:
  - A secret split across two writes more than a second apart.
  - A secret on a line longer than 16 KiB that straddles a piece.
  - Formats the rules do not know, such as a bare password. Egress rules
    and short-lived credentials remain the main control.
- Redaction is not optional and has no allowlist: a fake key in a log
  costs nothing when cut out.
