-- name: DeleteLinkCodesOf :exec
-- A user has at most one outstanding code per provider; expired codes of
-- anyone are dropped along the way.
DELETE FROM scm_link_codes
WHERE (provider = @provider AND user_id = @user_id) OR expires_at < @now;

-- name: InsertLinkCode :exec
INSERT INTO scm_link_codes (digest, provider, login, user_id, created_at, expires_at)
VALUES (@digest, @provider, @login, @user_id, @now, @expires_at);

-- name: TakeLinkCode :one
-- Uses a code up, but only when the login that posted it is the one it
-- was made for.
DELETE FROM scm_link_codes
WHERE digest = @digest AND provider = @provider AND login = @login AND expires_at > @now
RETURNING *;

-- name: DeleteIdentitiesFor :many
-- Frees the user's previous login and the login's previous user before a
-- new link.
DELETE FROM scm_identities
WHERE provider = @provider AND (user_id = @user_id OR login = @login)
RETURNING *;

-- name: InsertIdentity :one
INSERT INTO scm_identities (provider, login, user_id, linked_at)
VALUES (@provider, @login, @user_id, @now)
RETURNING *;

-- name: GetIdentityByLogin :one
SELECT * FROM scm_identities WHERE provider = @provider AND login = @login;

-- name: ListIdentities :many
-- Every link when user_id is empty.
SELECT * FROM scm_identities
WHERE @user_id::text = '' OR user_id = @user_id
ORDER BY provider, user_id;

-- name: DeleteIdentity :one
DELETE FROM scm_identities WHERE provider = @provider AND user_id = @user_id
RETURNING *;
