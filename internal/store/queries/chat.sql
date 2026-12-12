-- name: EnqueueChatMessages :execrows
-- Waiting human nodes of running runs in projects with spec.chat that have
-- no message yet.
INSERT INTO chat_messages (node_id, run_id, provider, channel, next_attempt_at, created_at, updated_at)
SELECT n.id, n.run_id, p.spec->'chat'->>'provider', p.spec->'chat'->>'channel', sqlc.arg(now)::timestamptz, sqlc.arg(now)::timestamptz, sqlc.arg(now)::timestamptz
FROM node_instances n
JOIN runs r ON r.id = n.run_id
JOIN resources p ON p.id = r.project_id
WHERE n.status = 'waiting_approval' AND n.type = 'human' AND r.status = 'running'
  AND p.deleted_at IS NULL AND p.spec->'chat'->>'provider' IS NOT NULL AND p.spec->'chat'->>'channel' IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM chat_messages c WHERE c.node_id = n.id)
ON CONFLICT (node_id) DO NOTHING;

-- name: ClaimChatMessage :one
-- An open message that is not posted yet or no longer shows its node:
-- the node stopped waiting, the run stopped, or decisions arrived.
SELECT c.* FROM chat_messages c
JOIN node_instances n ON n.id = c.node_id
JOIN runs r ON r.id = c.run_id
WHERE NOT c.closed AND c.next_attempt_at <= sqlc.arg(now)::timestamptz
  AND (c.message_id IS NULL OR n.status <> 'waiting_approval' OR r.status <> 'running'
       OR c.approvals <> (SELECT count(*) FROM approvals a WHERE a.node_id = c.node_id))
ORDER BY c.next_attempt_at, c.node_id
LIMIT 1
FOR UPDATE OF c SKIP LOCKED;

-- name: MarkChatMessage :exec
UPDATE chat_messages
SET channel = sqlc.arg(channel), message_id = sqlc.arg(message_id), approvals = sqlc.arg(approvals),
    closed = sqlc.arg(closed), attempts = 0, last_error = '', updated_at = sqlc.arg(now)
WHERE node_id = sqlc.arg(node_id);

-- name: FailChatMessage :exec
UPDATE chat_messages
SET attempts = attempts + 1, last_error = sqlc.arg(last_error), closed = sqlc.arg(closed),
    next_attempt_at = sqlc.arg(next_attempt_at), updated_at = sqlc.arg(now)
WHERE node_id = sqlc.arg(node_id);

-- name: CountNodeApprovals :one
SELECT count(*)::int FROM approvals WHERE node_id = $1;

-- name: IdentitiesOfUsers :many
SELECT login, user_id FROM scm_identities
WHERE provider = sqlc.arg(provider) AND user_id = ANY(sqlc.arg(users)::text[]);

-- name: ListRunChatMessages :many
SELECT * FROM chat_messages WHERE run_id = $1 ORDER BY created_at, node_id;
