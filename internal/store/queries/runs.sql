-- name: InsertRun :one
INSERT INTO runs (id, org_id, project_id, project, workflow, workflow_rev_id, snapshot, status,
                  inputs, triggered_by, branch, budget_usd, created_at, parent_run_id, parent_node_id, depth)
VALUES ($1, $2, $3, $4, $5, $6, $7, 'pending', $8, $9, $10, $11, $12, $13, $14, $15)
RETURNING *;

-- name: GetRun :one
SELECT * FROM runs WHERE id = $1;

-- name: ListRuns :many
-- Newest first; keyset on (created_at, id). Empty filters match everything.
SELECT * FROM runs
WHERE (sqlc.arg(project)::text = '' OR project = sqlc.arg(project))
  AND (sqlc.arg(status)::text = '' OR status = sqlc.arg(status))
  AND (NOT sqlc.arg(has_cursor)::bool
       OR (created_at, id) < (sqlc.arg(before_created)::timestamptz, sqlc.arg(before_id)::uuid))
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(page_size);

-- name: UpdateRunState :one
-- Optimistic: matches only the expected version.
UPDATE runs
SET status = sqlc.arg(status), error = sqlc.narg(error), outputs = COALESCE(sqlc.narg(outputs), outputs),
    started_at = COALESCE(started_at, sqlc.narg(started_at)),
    finished_at = COALESCE(finished_at, sqlc.narg(finished_at)),
    version = version + 1
WHERE id = sqlc.arg(id) AND version = sqlc.arg(version)
RETURNING *;

-- name: RequestRunCancel :one
UPDATE runs
SET cancel_requested_by = $2, cancel_reason = $3, version = version + 1
WHERE id = $1 AND status IN ('pending', 'running') AND cancel_requested_by IS NULL
RETURNING *;

-- name: LockRun :exec
-- Serializes changes to one run between API calls and engine workers.
SELECT pg_advisory_xact_lock(hashtextextended('bloomery.run.' || sqlc.arg(run_id)::uuid::text, 0));

-- name: TryLockRun :one
SELECT pg_try_advisory_xact_lock(hashtextextended('bloomery.run.' || sqlc.arg(run_id)::uuid::text, 0));

-- name: InsertNode :one
INSERT INTO node_instances (run_id, node_key, visit, item_index, parent_node_id, type, status, feedback, triggered_by, ready_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
RETURNING *;

-- name: ListNodes :many
SELECT * FROM node_instances WHERE run_id = $1 ORDER BY ready_at, node_key, visit;

-- name: UpdateNodeState :one
-- Optimistic: matches only the expected version.
UPDATE node_instances
SET status = sqlc.arg(status), error = sqlc.narg(error),
    outputs = COALESCE(sqlc.narg(outputs), outputs),
    started_at = COALESCE(started_at, sqlc.narg(started_at)),
    finished_at = COALESCE(finished_at, sqlc.narg(finished_at)),
    -- The first time a visit waits for approval (ADR 0059).
    waiting_since = COALESCE(waiting_since, sqlc.narg(waiting_since)),
    version = version + 1
WHERE id = sqlc.arg(id) AND version = sqlc.arg(version)
RETURNING *;

-- name: InsertTask :one
INSERT INTO tasks (id, node_id, run_id, kind, status, jobspec, jobspec_digest, attempt, idempotency_key,
                   created_at, req_harness, req_isolation, pool, req_labels)
VALUES ($1, $2, $3, $4, 'queued', $5, $6, $7, $8, $9, $10, $11, $12, $13)
ON CONFLICT (idempotency_key) DO NOTHING
RETURNING *;

-- name: ListTasks :many
SELECT * FROM tasks WHERE run_id = $1 ORDER BY created_at, id;

-- name: GetTask :one
SELECT * FROM tasks WHERE id = $1;

-- name: CancelTask :execrows
UPDATE tasks SET status = 'canceled', finished_at = $2, version = version + 1
WHERE id = $1 AND status IN ('queued', 'leased', 'running');

-- name: FinishTask :one
-- Completes a task that is still active; returns no row if it already finished.
UPDATE tasks SET status = $2, result = $3, error = $4, finished_at = $5, lease_expires_at = NULL, version = version + 1
WHERE id = $1 AND status IN ('queued', 'leased', 'running')
RETURNING *;

-- name: RequeueTask :execrows
UPDATE tasks SET status = 'queued', runner_id = NULL, lease_id = NULL, lease_expires_at = NULL, started_at = NULL,
    lease_count = lease_count + 1, version = version + 1
WHERE id = $1 AND status IN ('leased', 'running');

-- name: InsertApproval :one
INSERT INTO approvals (node_id, run_id, user_id, decision, comment, created_at, form, role)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (node_id, user_id) DO NOTHING
RETURNING *;

-- name: ListApprovals :many
SELECT * FROM approvals WHERE run_id = $1 ORDER BY created_at, id;

-- name: InsertSignal :one
INSERT INTO signals (run_id, name, payload, sent_by, created_at)
VALUES ($1, $2, $3, $4, $5)
RETURNING *;

-- name: ListSignals :many
SELECT * FROM signals WHERE run_id = $1 ORDER BY created_at, id;

-- name: ConsumeSignal :execrows
UPDATE signals SET consumed_by_node = $2 WHERE id = $1 AND consumed_by_node IS NULL;

-- name: InsertArtifact :one
INSERT INTO artifacts (run_id, node_id, task_id, name, path, sha256, size, store_uri, media_type, content, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
RETURNING id;

-- name: ListArtifacts :many
SELECT id, run_id, node_id, task_id, name, path, sha256, size, store_uri, media_type, created_at
FROM artifacts WHERE run_id = $1 ORDER BY created_at, id;

-- name: ListRunArtifacts :many
-- Artifacts with their node, for the API.
SELECT a.id, a.run_id, a.task_id, a.name, a.path, a.sha256, a.size, a.store_uri, a.media_type, a.created_at,
       n.node_key, n.visit, n.item_index
FROM artifacts a JOIN node_instances n ON n.id = a.node_id
WHERE a.run_id = $1 ORDER BY a.created_at, a.id;

-- name: LatestRunArtifacts :many
-- The newest artifact at each node, foreach item and path of a run,
-- newest first: what an approver looks at in the Inbox.
SELECT * FROM (
    SELECT DISTINCT ON (n.node_key, n.item_index, a.path)
           a.id, a.run_id, a.task_id, a.name, a.path, a.sha256, a.size, a.store_uri, a.media_type, a.created_at,
           n.node_key, n.visit, n.item_index
    FROM artifacts a JOIN node_instances n ON n.id = a.node_id
    WHERE a.run_id = @run_id
    ORDER BY n.node_key, n.item_index, a.path, a.created_at DESC, a.id DESC
) latest
ORDER BY created_at DESC, id DESC
LIMIT @max_rows;

-- name: GetRunArtifact :one
SELECT a.id, a.run_id, a.task_id, a.name, a.path, a.sha256, a.size, a.store_uri, a.media_type, a.created_at,
       a.content, n.node_key, n.visit
FROM artifacts a JOIN node_instances n ON n.id = a.node_id
WHERE a.run_id = $1 AND a.id = $2;

-- name: GetArtifactContent :one
SELECT content FROM artifacts WHERE id = $1;

-- name: UpsertWakeupNow :exec
-- Keeps the earliest due time when a wakeup already exists. Due now by
-- the database clock, the engine's only clock (ADR 0010), so a
-- server whose clock runs ahead of Postgres cannot delay a run.
INSERT INTO run_wakeups (run_id, due_at) VALUES ($1, now())
ON CONFLICT (run_id) DO UPDATE SET due_at = LEAST(run_wakeups.due_at, EXCLUDED.due_at);

-- name: NotifyWakeup :exec
SELECT pg_notify('bloomery_wakeup', sqlc.arg(run_id)::uuid::text);

-- name: ClaimWakeups :many
SELECT run_id, due_at FROM run_wakeups
WHERE due_at <= $1
ORDER BY due_at
LIMIT $2
FOR UPDATE SKIP LOCKED;

-- name: DeleteWakeup :exec
DELETE FROM run_wakeups WHERE run_id = $1;

-- name: SetWakeup :exec
-- Replaces the due time of a wakeup the caller holds locked.
UPDATE run_wakeups SET due_at = $2 WHERE run_id = $1;

-- name: ListInboxNodes :many
-- Human nodes waiting for approval and nodes blocked(budget), in active runs.
SELECT n.*, r.project, r.workflow, r.triggered_by AS run_triggered_by
FROM node_instances n JOIN runs r ON r.id = n.run_id
WHERE (n.status = 'waiting_approval' OR (n.status = 'blocked' AND n.error->>'code' = 'budget_exceeded'))
  AND r.status = 'running'
  AND (sqlc.arg(project)::text = '' OR r.project = sqlc.arg(project))
ORDER BY n.ready_at, n.id
LIMIT 500;

-- name: GetIdempotency :one
SELECT * FROM idempotency_keys WHERE actor = $1 AND method = $2 AND key = $3;

-- name: InsertIdempotency :exec
INSERT INTO idempotency_keys (actor, method, key, request_hash, response, created_at)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: GetRevision :one
SELECT * FROM resource_revisions WHERE resource_id = $1 AND generation = $2;

-- name: DBNow :one
-- The engine's single clock (ADR 0010): transaction start time.
SELECT now()::timestamptz;

-- name: ListExpiredLeaseIDs :many
SELECT id, run_id FROM tasks
WHERE status IN ('leased', 'running') AND lease_expires_at < $1
ORDER BY lease_expires_at
LIMIT $2;

-- name: GetTaskForUpdate :one
SELECT * FROM tasks WHERE id = $1 FOR UPDATE;

-- name: LockIdempotencyKey :exec
-- Serializes requests sharing an Idempotency-Key.
SELECT pg_advisory_xact_lock(hashtextextended('bloomery.idem.' || sqlc.arg(key)::text, 0));

-- name: GetNodeApproval :one
SELECT * FROM approvals WHERE node_id = $1 AND user_id = $2;

-- name: InsertAttestation :exec
INSERT INTO attestations (run_id, subject_kind, subject_id, predicate_type, envelope, digest, key_id, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (subject_kind, subject_id, predicate_type) DO NOTHING;

-- name: ListRunAttestations :many
SELECT * FROM attestations WHERE run_id = $1 ORDER BY created_at, id;

-- name: GetAttestation :one
SELECT * FROM attestations WHERE subject_kind = $1 AND subject_id = $2 AND predicate_type = $3;

-- name: UpsertServerKey :exec
INSERT INTO server_keys (key_id, public_key, created_at) VALUES ($1, $2, $3)
ON CONFLICT (key_id) DO NOTHING;

-- name: ListServerKeys :many
SELECT * FROM server_keys ORDER BY created_at;

-- name: SetNodeBudget :exec
-- Raises a node's ceiling; a node blocked(budget) becomes ready again.
UPDATE node_instances SET budget_usd = sqlc.arg(budget_usd)::numeric,
    status = CASE WHEN status = 'blocked' AND error->>'code' = 'budget_exceeded' THEN 'ready' ELSE status END,
    error = CASE WHEN status = 'blocked' AND error->>'code' = 'budget_exceeded' THEN NULL ELSE error END,
    version = version + 1
WHERE id = sqlc.arg(id);

-- name: SetRunBudget :exec
UPDATE runs SET budget_usd = sqlc.arg(budget_usd)::numeric, version = version + 1 WHERE id = sqlc.arg(id);

-- name: UnblockBudgetNodes :exec
-- After the run ceiling is raised: blocked(budget) nodes are reconsidered.
UPDATE node_instances SET status = 'ready', error = NULL, version = version + 1
WHERE run_id = sqlc.arg(run_id) AND status = 'blocked' AND error->>'code' = 'budget_exceeded';

-- name: ListRunsForInbound :many
-- Running runs of a project an inbound webhook may signal; an empty branch
-- matches every run of the project.
SELECT id FROM runs
WHERE project = sqlc.arg(project) AND status = 'running'
  AND (sqlc.arg(branch)::text = '' OR branch = sqlc.arg(branch))
ORDER BY created_at, id
LIMIT 100;

-- name: RecordInboundDelivery :execrows
-- Returns 0 when the delivery was already recorded (a replay).
INSERT INTO inbound_deliveries (provider, project, delivery_id, received_at)
VALUES ($1, $2, $3, $4)
ON CONFLICT DO NOTHING;

-- name: ForgetInboundDelivery :exec
DELETE FROM inbound_deliveries WHERE provider = $1 AND project = $2 AND delivery_id = $3;

-- name: PruneInboundDeliveries :exec
DELETE FROM inbound_deliveries WHERE received_at < $1;

-- name: GetRunStatus :one
SELECT status FROM runs WHERE id = $1;

-- name: ListChildRuns :many
-- The runs subflow nodes of a run started (ADR 0044).
SELECT id, parent_node_id, status, outputs, error FROM runs
WHERE parent_run_id = $1
ORDER BY created_at, id;

-- name: ListActiveChildRunIDs :many
SELECT id FROM runs WHERE parent_run_id = $1 AND status IN ('pending', 'running');

-- name: ListStrandedSubflowRuns :many
-- Runs a lost post-commit wake left waiting (ADR 0044): active children of
-- finished parents, and active parents whose running subflow node's child
-- has finished, with no wakeup due: a later one (a wait's timeout) would
-- leave them waiting until then.
SELECT c.id AS run_id FROM runs c JOIN runs p ON p.id = c.parent_run_id
WHERE c.status IN ('pending', 'running') AND p.status IN ('succeeded', 'failed', 'canceled')
  AND NOT EXISTS (SELECT 1 FROM run_wakeups w WHERE w.run_id = c.id AND w.due_at <= sqlc.arg(now))
UNION
SELECT p.id AS run_id FROM runs c
JOIN runs p ON p.id = c.parent_run_id
JOIN node_instances n ON n.id = c.parent_node_id
WHERE c.status IN ('succeeded', 'failed', 'canceled') AND n.status = 'running'
  AND p.status IN ('pending', 'running')
  AND NOT EXISTS (SELECT 1 FROM run_wakeups w WHERE w.run_id = p.id AND w.due_at <= sqlc.arg(now))
LIMIT sqlc.arg(max_rows);

-- name: HoldRun :exec
-- Holds a run the engine cannot process (ADR 0067).
UPDATE runs SET held_at = sqlc.arg(now), held_reason = sqlc.arg(reason), version = version + 1
WHERE id = sqlc.arg(id);

-- name: ReleaseRun :execrows
-- Clears a hold; zero rows when the run was not held.
UPDATE runs SET held_at = NULL, held_reason = NULL, version = version + 1
WHERE id = $1 AND held_at IS NOT NULL;
