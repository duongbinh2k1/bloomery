-- name: InsertSkillBundle :execrows
-- The first push of a digest wins; later pushes of the same bytes are no-ops.
INSERT INTO skill_bundles (digest, name, risk_tier, size_bytes, files, pushed_by, pushed_at)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (digest) DO NOTHING;

-- name: GetSkillBundle :one
SELECT * FROM skill_bundles WHERE digest = $1;

-- name: ListSkillBundles :many
SELECT * FROM skill_bundles WHERE digest = ANY(sqlc.arg(digests)::text[]);

-- name: InsertSkillApproval :execrows
INSERT INTO skill_approvals (scope, name, digest, approved_by, approved_at)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (scope, name, digest) DO NOTHING;

-- name: GetSkillApproval :one
SELECT * FROM skill_approvals WHERE scope = $1 AND name = $2 AND digest = $3;

-- name: ListSkillApprovals :many
SELECT * FROM skill_approvals WHERE scope = ANY(sqlc.arg(scopes)::text[]);

-- name: LatestRevisionAuthor :one
-- Who wrote the current generation of a live resource.
SELECT rv.created_by FROM resource_revisions rv
JOIN resources r ON r.id = rv.resource_id AND rv.generation = r.generation
WHERE r.kind = $1 AND r.scope = $2 AND r.name = $3 AND r.deleted_at IS NULL;

-- name: InsertMcpServerApproval :execrows
INSERT INTO mcp_server_approvals (scope, name, digest, approved_by, approved_at)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (scope, name, digest) DO NOTHING;

-- name: GetMcpServerApproval :one
SELECT * FROM mcp_server_approvals WHERE scope = $1 AND name = $2 AND digest = $3;

-- name: InsertSkillBundleSource :execrows
-- A source a bundle was fetched from by the server (ADR 0076).
INSERT INTO skill_bundle_sources (digest, source, resolved, fetched_by, fetched_at)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (digest, source) DO NOTHING;

-- name: GetSkillBundleSource :one
SELECT * FROM skill_bundle_sources WHERE digest = $1 AND source = $2;
