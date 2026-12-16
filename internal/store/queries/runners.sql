-- Runners and the task lease protocol (DESIGN §12; ADR 0012).

-- name: InsertJoinToken :one
INSERT INTO join_tokens (id, token_hash, pool, created_by, created_at, expires_at)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING *;

-- name: ClaimJoinToken :one
-- Uses a join token once; returns no row if it is unknown, used or expired.
UPDATE join_tokens SET used_at = sqlc.arg(now), runner_id = sqlc.arg(runner_id)
WHERE token_hash = sqlc.arg(token_hash) AND used_at IS NULL AND expires_at > sqlc.arg(now)
RETURNING *;

-- name: InsertRunner :one
INSERT INTO runners (id, name, pool, public_key, key_id, credential_hash, labels, harnesses,
                     isolation, isolation_rank, capabilities, created_at, last_seen_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $12)
RETURNING *;

-- name: GetRunnerByCredential :one
SELECT * FROM runners WHERE credential_hash = $1 AND revoked_at IS NULL;

-- name: GetRunner :one
SELECT * FROM runners WHERE id = $1;

-- name: TouchRunner :exec
UPDATE runners SET last_seen_at = $2 WHERE id = $1;

-- name: ListRunners :many
SELECT * FROM runners ORDER BY created_at, id;

-- name: RevokeRunner :execrows
UPDATE runners SET revoked_at = $2 WHERE id = $1 AND revoked_at IS NULL;

-- name: NextQueuedTask :one
-- The oldest queued task this runner can take (DESIGN §12.2). Locks the row;
-- the caller then takes the run lock without waiting and leases it.
SELECT id, run_id FROM tasks
WHERE status = 'queued' AND pool = sqlc.arg(pool) AND kind = ANY(sqlc.arg(kinds)::text[])
  AND (req_harness = '' OR req_harness = ANY(sqlc.arg(harnesses)::text[]))
  AND req_isolation <= sqlc.arg(isolation_rank)
  AND req_labels <@ sqlc.arg(labels)::text[]
  AND NOT (id = ANY(sqlc.arg(skip)::uuid[]))
ORDER BY created_at, id
LIMIT 1
FOR UPDATE SKIP LOCKED;

-- name: LeaseTask :one
-- The lease runs on the database clock, which the engine's sweep of expired
-- leases uses (ADR 0010); a server clock off from it would end leases early
-- or late.
UPDATE tasks SET status = 'leased', runner_id = sqlc.narg(runner_id), lease_id = sqlc.arg(lease_id),
    lease_expires_at = now() + make_interval(secs => sqlc.arg(lease_seconds)::float8), started_at = COALESCE(started_at, sqlc.arg(now)),
    version = version + 1
WHERE id = sqlc.arg(id) AND status = 'queued'
RETURNING *;

-- name: HeartbeatTask :one
-- Extends a live lease; returns no row if the lease is gone. Database
-- clock, as LeaseTask.
UPDATE tasks SET lease_expires_at = now() + make_interval(secs => sqlc.arg(lease_seconds)::float8),
    status = 'running', version = version + 1
WHERE id = sqlc.arg(id) AND lease_id = sqlc.arg(lease_id) AND status IN ('leased', 'running')
  AND lease_expires_at > now()
RETURNING *;

-- name: CompleteTask :one
UPDATE tasks SET status = sqlc.arg(status), result = sqlc.arg(result), error = sqlc.arg(error),
    cost_usd = cost_usd + sqlc.arg(cost_usd), complete_key = sqlc.arg(complete_key), finished_at = sqlc.arg(now),
    lease_expires_at = NULL, version = version + 1
WHERE id = sqlc.arg(id) AND lease_id = sqlc.arg(lease_id) AND status IN ('leased', 'running')
RETURNING *;

-- name: InsertTaskLog :exec
INSERT INTO task_logs (task_id, seq, stream, data, created_at)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (task_id, seq) DO NOTHING;

-- name: TaskLogBytes :one
SELECT COALESCE(sum(octet_length(data)), 0)::bigint AS bytes, COALESCE(max(seq), 0)::bigint AS last_seq
FROM task_logs WHERE task_id = $1;

-- name: ListTaskLogs :many
SELECT * FROM task_logs WHERE task_id = $1 AND seq > $2 ORDER BY seq LIMIT $3;

-- name: InsertMergeRequest :one
INSERT INTO merge_requests (run_id, node_id, task_id, provider, external_id, url, source_branch,
                            target_branch, source_sha, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (task_id) DO UPDATE SET url = EXCLUDED.url
RETURNING *;

-- name: ListMergeRequests :many
SELECT * FROM merge_requests WHERE run_id = $1 ORDER BY created_at, id;

-- name: ListTaskArtifacts :many
SELECT * FROM artifacts WHERE task_id = $1 ORDER BY created_at, id;

-- name: SetTaskGatewayKey :exec
UPDATE tasks SET gateway_key_id = sqlc.narg(key_id)
WHERE id = sqlc.arg(id) AND lease_id = sqlc.arg(lease_id);

-- name: AddNodeCost :exec
UPDATE node_instances SET cost_usd = cost_usd + sqlc.arg(cost_usd)::numeric WHERE id = sqlc.arg(id);

-- name: AddRunCost :one
UPDATE runs SET cost_usd = cost_usd + sqlc.arg(cost_usd)::numeric WHERE id = sqlc.arg(id)
RETURNING parent_run_id, parent_node_id;

-- name: ClaimUncommentedMergeRequest :one
-- A merge request whose run has a run attestation and whose verification
-- result is not commented yet; locked so replicas comment each once.
SELECT mr.* FROM merge_requests mr
WHERE mr.verification_commented_at IS NULL
  AND EXISTS (SELECT 1 FROM attestations a WHERE a.subject_kind = 'run' AND a.subject_id = mr.run_id)
ORDER BY mr.created_at, mr.id
LIMIT 1
FOR UPDATE OF mr SKIP LOCKED;

-- name: MarkMergeRequestCommented :exec
UPDATE merge_requests SET verification_commented_at = @now WHERE id = @id;

-- name: ClaimMergeRequestForCheck :one
-- A merge request whose run has a run attestation, whose evidence status
-- is not reported yet and is not waiting to retry (ADR 0060); locked so
-- replicas report each once.
SELECT mr.* FROM merge_requests mr
WHERE mr.check_reported_at IS NULL
  AND (mr.check_retry_at IS NULL OR mr.check_retry_at <= @now)
  AND EXISTS (SELECT 1 FROM attestations a WHERE a.subject_kind = 'run' AND a.subject_id = mr.run_id)
ORDER BY mr.created_at, mr.id
LIMIT 1
FOR UPDATE OF mr SKIP LOCKED;

-- name: MarkMergeRequestCheckReported :exec
UPDATE merge_requests SET check_reported_at = @now WHERE id = @id;

-- name: DeferMergeRequestCheck :exec
UPDATE merge_requests SET check_attempts = check_attempts + 1, check_retry_at = @retry_at WHERE id = @id;

-- name: InsertGatewayKey :exec
INSERT INTO gateway_keys (key_id, task_id, lease_id, issued_at, expires_at)
VALUES (sqlc.arg(key_id), sqlc.arg(task_id), sqlc.arg(lease_id), sqlc.arg(now), sqlc.arg(expires_at));

-- name: ListEndedLeaseKeys :many
-- Unexpired keys not yet revoked whose lease ended: the task no longer
-- holds that lease (ADR 0068), which never becomes false again.
SELECT k.key_id, k.task_id, t.run_id FROM gateway_keys k
JOIN tasks t ON t.id = k.task_id
WHERE k.revoked_at IS NULL AND k.expires_at > sqlc.arg(now)
  AND (t.lease_id IS DISTINCT FROM k.lease_id OR t.status NOT IN ('leased', 'running'))
ORDER BY k.issued_at
LIMIT sqlc.arg(max_keys);

-- name: MarkGatewayKeyRevoked :exec
-- A key revoked before its lease was charged (the lease ended without
-- completing) settles once its usage is final (ADR 0069).
UPDATE gateway_keys SET revoked_at = sqlc.arg(now),
    settles_at = CASE WHEN ended_at IS NULL THEN sqlc.narg(settles_at) ELSE settles_at END,
    ended_at = coalesce(ended_at, sqlc.arg(now))
WHERE key_id = sqlc.arg(key_id) AND revoked_at IS NULL;

-- name: ChargeGatewayKey :exec
-- Records what CompleteTask charged for its lease's key.
UPDATE gateway_keys SET charged_usd = sqlc.arg(charged_usd), ended_at = sqlc.arg(now), settles_at = sqlc.narg(settles_at)
WHERE key_id = sqlc.arg(key_id);

-- name: ListTaskGatewayKeys :many
SELECT * FROM gateway_keys WHERE task_id = $1 ORDER BY issued_at;

-- name: ClaimUnsettledKeys :many
-- Claims keys whose usage is due to be read again by moving their next
-- read to retry_at, so a replica that dies mid-read leaves them to be
-- retried (ADR 0069).
UPDATE gateway_keys k SET settles_at = sqlc.arg(retry_at)
FROM tasks t
WHERE t.id = k.task_id AND k.key_id IN (
    SELECT due.key_id FROM gateway_keys due
    WHERE due.settles_at <= sqlc.arg(now)
    ORDER BY due.settles_at
    LIMIT sqlc.arg(max_keys)
    FOR UPDATE SKIP LOCKED)
RETURNING k.key_id, k.task_id, t.run_id, k.ended_at;

-- name: GetUnsettledKeyForUpdate :one
SELECT * FROM gateway_keys WHERE key_id = $1 AND settles_at IS NOT NULL FOR UPDATE;

-- name: SettleGatewayKey :exec
UPDATE gateway_keys SET charged_usd = sqlc.arg(charged_usd), settles_at = NULL WHERE key_id = sqlc.arg(key_id);

-- name: StopSettlingGatewayKey :exec
UPDATE gateway_keys SET settles_at = NULL WHERE key_id = $1;

-- name: AddTaskCost :one
-- Adds a key's settled difference to its task; the completing lease's
-- figure also replaces the result's gatewayUsage.
UPDATE tasks SET cost_usd = cost_usd + sqlc.arg(diff),
    result = CASE WHEN complete_key IS NOT NULL AND lease_id = sqlc.arg(lease_id)
        THEN jsonb_set(coalesce(result, '{}'), '{gatewayUsage}', sqlc.arg(usage)::jsonb) ELSE result END
WHERE id = sqlc.arg(id)
RETURNING *;
