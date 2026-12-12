-- name: LockResourceWrites :exec
-- Serializes resource writes so admission sees a stable set of resources.
SELECT pg_advisory_xact_lock(7366275650317516356);

-- name: GetResourceAny :one
-- Live or soft-deleted, locked for update.
SELECT * FROM resources
WHERE kind = $1 AND scope = $2 AND name = $3
FOR UPDATE;

-- name: GetResource :one
SELECT * FROM resources
WHERE kind = $1 AND scope = $2 AND name = $3 AND deleted_at IS NULL;

-- name: FindLiveByKindName :many
-- Live resources of a kind with a name, in any of the given scopes.
SELECT * FROM resources
WHERE kind = $1 AND name = $2 AND scope = ANY(sqlc.arg(scopes)::text[]) AND deleted_at IS NULL;

-- name: ListLiveByKindScopes :many
SELECT * FROM resources
WHERE kind = $1 AND scope = ANY(sqlc.arg(scopes)::text[]) AND deleted_at IS NULL
ORDER BY scope, name;

-- name: GetLiveProject :one
SELECT * FROM resources
WHERE kind = 'Project' AND name = $1 AND deleted_at IS NULL;

-- name: GetLiveOrganization :one
SELECT * FROM resources
WHERE kind = 'Organization' AND deleted_at IS NULL;

-- name: InsertResource :one
INSERT INTO resources (kind, scope, name, generation, spec, labels, created_at, updated_at)
VALUES ($1, $2, $3, 1, $4, $5, $6, $6)
RETURNING *;

-- name: UpdateResource :one
-- Also revives a soft-deleted resource.
UPDATE resources
SET spec = $2, labels = $3, generation = generation + 1, updated_at = $4, deleted_at = NULL
WHERE id = $1
RETURNING *;

-- name: SoftDeleteResource :one
UPDATE resources SET deleted_at = $2, updated_at = $2
WHERE id = $1 AND deleted_at IS NULL
RETURNING *;

-- name: InsertRevision :exec
INSERT INTO resource_revisions (resource_id, generation, spec, labels, created_by, created_at)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: ListRevisions :many
SELECT * FROM resource_revisions WHERE resource_id = $1 ORDER BY generation DESC;

-- name: ListResources :many
-- Keyset pagination over (kind, scope, name); empty filters match everything.
SELECT * FROM resources
WHERE deleted_at IS NULL
  AND (sqlc.arg(kind)::text = '' OR kind = sqlc.arg(kind))
  AND (sqlc.arg(scope)::text = '' OR scope = sqlc.arg(scope))
  AND (kind, scope, name) > (sqlc.arg(after_kind)::text, sqlc.arg(after_scope)::text, sqlc.arg(after_name)::text)
ORDER BY kind, scope, name
LIMIT sqlc.arg(page_size);

-- name: CountLiveInScope :one
-- Live resources whose scope is exactly s or nested below s (s/...).
SELECT count(*) FROM resources
WHERE deleted_at IS NULL
  AND (scope = sqlc.arg(s)::text OR scope LIKE sqlc.arg(s)::text || '/%');

-- name: CountLiveExceptKind :one
SELECT count(*) FROM resources WHERE deleted_at IS NULL AND kind <> $1;

-- name: FindLiveByKindNameAnyScope :many
-- Live resources of a kind with a name, in every scope (ADR 0025 sharedWith).
SELECT * FROM resources
WHERE kind = $1 AND name = $2 AND deleted_at IS NULL
ORDER BY scope;

-- name: ListLiveByKind :many
SELECT * FROM resources WHERE kind = $1 AND deleted_at IS NULL ORDER BY scope, name;
