-- SCIM 2.0 provisioning (ADR 0048).

-- name: InsertSCIMUser :one
INSERT INTO scim_users (user_name, external_id, display_name, active, created_at, updated_at)
VALUES (@user_name, sqlc.narg(external_id), sqlc.narg(display_name), @active, @now, @now)
RETURNING *;

-- name: GetSCIMUser :one
SELECT * FROM scim_users WHERE id = @id AND deleted_at IS NULL;

-- name: GetSCIMUserForUpdate :one
SELECT * FROM scim_users WHERE id = @id AND deleted_at IS NULL FOR UPDATE;

-- name: UpdateSCIMUser :one
UPDATE scim_users SET user_name = @user_name, external_id = sqlc.narg(external_id),
    display_name = sqlc.narg(display_name), active = @active, updated_at = @now
WHERE id = @id AND deleted_at IS NULL
RETURNING *;

-- name: DeleteSCIMUser :exec
-- Keeps a tombstone, so the user stays blocked.
UPDATE scim_users SET active = false, deleted_at = @now, updated_at = @now WHERE id = @id;

-- name: SCIMUserNameTaken :one
SELECT EXISTS (SELECT 1 FROM scim_users
    WHERE lower(user_name) = lower(@user_name) AND deleted_at IS NULL AND id <> @id);

-- name: ListSCIMUsers :many
SELECT * FROM scim_users
WHERE deleted_at IS NULL
  AND (sqlc.narg(user_name)::text IS NULL OR lower(user_name) = lower(sqlc.narg(user_name)))
  AND (sqlc.narg(external_id)::text IS NULL OR external_id = sqlc.narg(external_id))
ORDER BY created_at, id
LIMIT @max_rows OFFSET @skip;

-- name: CountSCIMUsers :one
SELECT count(*) FROM scim_users
WHERE deleted_at IS NULL
  AND (sqlc.narg(user_name)::text IS NULL OR lower(user_name) = lower(sqlc.narg(user_name)))
  AND (sqlc.narg(external_id)::text IS NULL OR external_id = sqlc.narg(external_id));

-- name: SCIMUserBlocked :one
-- True when SCIM manages user_name and no live, active user has it: the
-- user was deactivated or deleted (ADR 0048).
SELECT COALESCE(NOT bool_or(active AND deleted_at IS NULL), false)::boolean FROM scim_users
WHERE lower(user_name) = lower(@user_name);

-- name: InsertSCIMGroup :one
INSERT INTO scim_groups (display_name, external_id, created_at, updated_at)
VALUES (@display_name, sqlc.narg(external_id), @now, @now)
RETURNING *;

-- name: GetSCIMGroup :one
SELECT * FROM scim_groups WHERE id = @id;

-- name: GetSCIMGroupForUpdate :one
SELECT * FROM scim_groups WHERE id = @id FOR UPDATE;

-- name: UpdateSCIMGroup :one
UPDATE scim_groups SET display_name = @display_name, external_id = sqlc.narg(external_id), updated_at = @now
WHERE id = @id
RETURNING *;

-- name: DeleteSCIMGroup :exec
DELETE FROM scim_groups WHERE id = @id;

-- name: SCIMGroupNameTaken :one
SELECT EXISTS (SELECT 1 FROM scim_groups WHERE display_name = @display_name AND id <> @id);

-- name: ListSCIMGroups :many
SELECT * FROM scim_groups
WHERE (sqlc.narg(display_name)::text IS NULL OR display_name = sqlc.narg(display_name))
  AND (sqlc.narg(external_id)::text IS NULL OR external_id = sqlc.narg(external_id))
ORDER BY created_at, id
LIMIT @max_rows OFFSET @skip;

-- name: CountSCIMGroups :one
SELECT count(*) FROM scim_groups
WHERE (sqlc.narg(display_name)::text IS NULL OR display_name = sqlc.narg(display_name))
  AND (sqlc.narg(external_id)::text IS NULL OR external_id = sqlc.narg(external_id));

-- name: SCIMGroupMembers :many
SELECT u.id, u.user_name, u.display_name FROM scim_group_members m
JOIN scim_users u ON u.id = m.user_id
WHERE m.group_id = @group_id AND u.deleted_at IS NULL
ORDER BY u.user_name, u.id;

-- name: AddSCIMGroupMembers :exec
INSERT INTO scim_group_members (group_id, user_id)
SELECT @group_id, u FROM unnest(@user_ids::uuid[]) AS u
ON CONFLICT DO NOTHING;

-- name: RemoveSCIMGroupMembers :exec
DELETE FROM scim_group_members WHERE group_id = @group_id AND user_id = ANY(@user_ids::uuid[]);

-- name: RemoveSCIMUserMemberships :exec
DELETE FROM scim_group_members WHERE user_id = @user_id;

-- name: LiveSCIMUserIDs :many
-- Which of ids are live users; the rest are unknown.
SELECT id FROM scim_users WHERE id = ANY(@ids::uuid[]) AND deleted_at IS NULL;

-- name: SCIMGroupNamesOfUser :many
SELECT g.display_name FROM scim_group_members m
JOIN scim_groups g ON g.id = m.group_id
WHERE m.user_id = @user_id
ORDER BY g.display_name;

-- name: ActiveSCIMUsers :many
-- The live, active users among ids, to resync after a group change.
SELECT * FROM scim_users WHERE id = ANY(@ids::uuid[]) AND deleted_at IS NULL AND active;

-- name: LockSCIM :exec
-- SCIM writes are rare: one at a time keeps memberships consistent.
SELECT pg_advisory_xact_lock(hashtextextended('bloomery.scim', 0));

-- name: LockSCIMShared :exec
-- Taken before issuing a credential, so it cannot slip past a concurrent
-- deactivation (ADR 0048).
SELECT pg_advisory_xact_lock_shared(hashtextextended('bloomery.scim', 0));
