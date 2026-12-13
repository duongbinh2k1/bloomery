-- name: InsertSCMToken :exec
INSERT INTO scm_tokens (provider, token_id, task_id, lease_id, repo_url, issued_at, expires_at)
VALUES (sqlc.arg(provider), sqlc.arg(token_id), sqlc.arg(task_id), sqlc.arg(lease_id), sqlc.arg(repo_url),
    sqlc.arg(now), sqlc.narg(expires_at));

-- name: ListEndedLeaseSCMTokens :many
-- Unexpired tokens not yet revoked whose lease ended: the task no longer
-- holds that lease (ADR 0070, as ADR 0068 for gateway keys), which never
-- becomes false again. task_id, when set, limits them to one task. Tokens
-- never tried come first, then the least recently tried, so tokens that
-- keep failing do not hold up the others.
SELECT k.provider, k.token_id, k.repo_url, k.task_id, t.run_id FROM scm_tokens k
JOIN tasks t ON t.id = k.task_id
WHERE k.revoked_at IS NULL AND (k.expires_at IS NULL OR k.expires_at > sqlc.arg(now))
  AND (t.lease_id IS DISTINCT FROM k.lease_id OR t.status NOT IN ('leased', 'running'))
  AND (sqlc.narg(task_id)::uuid IS NULL OR k.task_id = sqlc.narg(task_id))
ORDER BY k.attempted_at NULLS FIRST, k.issued_at
LIMIT sqlc.arg(max_tokens);

-- name: MarkSCMTokenRevoked :exec
UPDATE scm_tokens SET revoked_at = sqlc.arg(now)
WHERE provider = sqlc.arg(provider) AND token_id = sqlc.arg(token_id) AND revoked_at IS NULL;

-- name: MarkSCMTokenAttempted :exec
UPDATE scm_tokens SET attempted_at = sqlc.arg(now)
WHERE provider = sqlc.arg(provider) AND token_id = sqlc.arg(token_id) AND revoked_at IS NULL;

-- name: ListTaskSCMTokens :many
SELECT * FROM scm_tokens WHERE task_id = $1 ORDER BY issued_at;
