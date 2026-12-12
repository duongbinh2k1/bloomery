-- name: InsertAPIToken :one
INSERT INTO api_tokens (user_id, name, digest, created_at, expires_at)
VALUES (@user_id, @name, @digest, @now, @expires_at)
RETURNING *;

-- name: TouchAPIToken :exec
UPDATE api_tokens SET last_used_at = @now
WHERE id = @id AND (last_used_at IS NULL OR last_used_at < @stale_before);

-- name: GetLiveAPIToken :one
SELECT * FROM api_tokens WHERE digest = @digest AND revoked_at IS NULL AND expires_at > @now;

-- name: ListAPITokens :many
SELECT * FROM api_tokens WHERE user_id = @user_id ORDER BY created_at DESC, id;

-- name: RevokeAPIToken :one
UPDATE api_tokens SET revoked_at = @now
WHERE id = @id AND user_id = @user_id AND revoked_at IS NULL
RETURNING *;

-- name: InsertSession :exec
INSERT INTO sessions (digest, user_id, method, created_at, expires_at)
VALUES (@digest, @user_id, @method, @now, @expires_at);

-- name: GetLiveSession :one
SELECT * FROM sessions WHERE digest = @digest AND revoked_at IS NULL AND expires_at > @now;

-- name: RevokeSession :one
UPDATE sessions SET revoked_at = @now WHERE digest = @digest AND revoked_at IS NULL RETURNING *;

-- name: DeleteExpiredSessions :exec
DELETE FROM sessions WHERE expires_at < @before;

-- name: ActiveUserGroups :many
-- The groups user is in now, from every source (ADR 0043).
SELECT DISTINCT group_name FROM user_groups
WHERE user_id = sqlc.arg(user_id) AND (expires_at IS NULL OR expires_at > sqlc.arg(now))
ORDER BY group_name;

-- name: UserGroupsBySource :many
SELECT group_name FROM user_groups
WHERE user_id = sqlc.arg(user_id) AND source = sqlc.arg(source)
ORDER BY group_name;

-- name: DeleteUserGroupsBySource :exec
DELETE FROM user_groups WHERE user_id = sqlc.arg(user_id) AND source = sqlc.arg(source);

-- name: InsertUserGroups :exec
INSERT INTO user_groups (user_id, group_name, source, synced_at, expires_at)
SELECT sqlc.arg(user_id), g, sqlc.arg(source), sqlc.arg(synced_at), sqlc.narg(expires_at)
FROM unnest(sqlc.arg(groups)::text[]) AS g;

-- name: UsersInGroups :many
-- Users with an unexpired membership of any of groups.
SELECT DISTINCT user_id FROM user_groups
WHERE group_name = ANY(sqlc.arg(groups)::text[]) AND (expires_at IS NULL OR expires_at > sqlc.arg(now))
ORDER BY user_id;

-- name: RevokeUserAPITokens :many
-- Every live token of user (ADR 0048).
UPDATE api_tokens SET revoked_at = @now
WHERE user_id = @user_id AND revoked_at IS NULL AND expires_at > @now
RETURNING id;

-- name: RevokeUserSessions :execrows
UPDATE sessions SET revoked_at = @now
WHERE user_id = @user_id AND revoked_at IS NULL AND expires_at > @now;

-- name: DeleteUserGroups :exec
DELETE FROM user_groups WHERE user_id = sqlc.arg(user_id);
