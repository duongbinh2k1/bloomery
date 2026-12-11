# 0022 — Process metrics: definitions and accepted runs

- Status: Accepted
- Date: 2026-12-11

## Context
DESIGN §22.2 names six process metrics but leaves their exact counting
open: what "a node" is when foreach and loops create many instances, what
counts as human intervention, and how the server learns that a merge
request was merged. Metrics must be filterable by project, workflow, pack
and time.

## Decision
- Two SQL views (migration 0012) hold the shape; one sqlc query returns
  counts and medians, and the service computes ratios. A metric without
  samples is reported as unset, not zero.
- Only top-level runs count; child runs are inside their parent's cost.
- A **node group** is one node key (or one foreach item of it) across its
  visits. `firstPassRate` = finished agent groups that succeeded at visit 1
  and were never revisited / finished agent groups. `reworkAvg` = average
  of visits − 1 over groups with more than one visit.
- `approvalWait` = median of finish − start of decided human nodes.
  `leadTime` = median of finish − creation of succeeded runs.
- `autoRate` = succeeded non-human groups that carried no reviewer
  feedback and no raised budget / succeeded non-human groups.
- **Accepted runs.** `scm.InboundEvent` gains `MergedMR`; the GitLab
  provider maps a merged "Merge Request Hook" to it (and to the signal
  `scm.mr.merged`). The server stamps `merge_requests.merged_at` for that
  project's merge request, with audit and a `dev.bloomery.mr.merged` event.
  `costPerAccepted` = total cost of the filtered runs / runs with a merged
  merge request.
- Runs freeze their project's pack names in the snapshot (`packs`), so the
  pack filter reflects the packs in force when the run started.
- A project filter needs read access to the project; metrics across
  projects need org-admin.

## Consequences
- Metrics are computed on demand; at v0.1 volumes no materialization is
  needed. A materialized view can replace the plain ones later without
  changing the API.
- Runs created before migration 0012 have no `packs` and never match a
  pack filter.

## Alternatives considered
- Polling the SCM for merge state: needs credentials and rate budget per
  MR; webhooks are already verified per provider.
- Counting every NodeInstance: loops and foreach items would weigh
  first-pass and auto rates by how often a node was retried.
