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

-- name: LastAudit :one
SELECT id, hash FROM audit_log WHERE org_id = $1 ORDER BY id DESC LIMIT 1;

-- name: ListAuditOrgs :many
SELECT DISTINCT org_id FROM audit_log;

-- name: InsertAuditCheckpoint :exec
INSERT INTO audit_checkpoints (org_id, last_id, last_hash, key_id, envelope, created_at)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: LastAuditCheckpoint :one
SELECT * FROM audit_checkpoints WHERE org_id = $1 ORDER BY id DESC LIMIT 1;

-- name: ListAuditCheckpoints :many
SELECT * FROM audit_checkpoints WHERE org_id = $1 ORDER BY id;
