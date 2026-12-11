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
