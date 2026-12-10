-- name: LockAuditChain :exec
-- Serializes appends to one org's hash chain.
SELECT pg_advisory_xact_lock(hashtextextended('bloomery.audit.' || sqlc.arg(org_id)::uuid::text, 0));

-- name: LastAuditHash :one
SELECT hash FROM audit_log WHERE org_id = $1 ORDER BY id DESC LIMIT 1;

-- name: InsertAudit :one
INSERT INTO audit_log (org_id, ts, actor, action, target, data, prev_hash, hash)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
RETURNING id;

-- name: ListAudit :many
SELECT * FROM audit_log WHERE org_id = $1 AND id > $2 ORDER BY id LIMIT $3;
