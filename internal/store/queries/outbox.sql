-- name: InsertOutbox :exec
INSERT INTO outbox (event_type, subject, payload, created_at) VALUES ($1, $2, $3, $4);

-- name: ClaimOutbox :many
SELECT * FROM outbox WHERE dispatched_at IS NULL ORDER BY id LIMIT sqlc.arg(max) FOR UPDATE SKIP LOCKED;

-- name: MarkOutboxDispatched :exec
UPDATE outbox SET dispatched_at = sqlc.arg(now) WHERE id = ANY(sqlc.arg(ids)::bigint[]);

-- name: InsertDelivery :exec
INSERT INTO webhook_deliveries (outbox_id, sink, status, next_attempt_at, created_at)
VALUES (sqlc.arg(outbox_id), sqlc.arg(sink), 'pending', sqlc.arg(now), sqlc.arg(now))
ON CONFLICT (outbox_id, sink) DO NOTHING;

-- name: ClaimDeliveries :many
-- Due deliveries; next_attempt_at moves to lease_until so a dispatcher that
-- dies mid-attempt leaves them to be retried.
WITH due AS (
    SELECT w.id FROM webhook_deliveries w
    WHERE w.status = 'pending' AND w.next_attempt_at <= sqlc.arg(now)
    ORDER BY w.next_attempt_at, w.id LIMIT sqlc.arg(max) FOR UPDATE SKIP LOCKED
)
UPDATE webhook_deliveries d SET next_attempt_at = sqlc.arg(lease_until)
FROM due, outbox o
WHERE d.id = due.id AND o.id = d.outbox_id
RETURNING d.id, d.sink, d.attempts, d.created_at, o.id AS outbox_id, o.event_type, o.subject, o.payload,
    o.created_at AS event_time;

-- name: RecordDeliverySuccess :exec
UPDATE webhook_deliveries SET status = 'succeeded', attempts = attempts + 1, last_attempt_at = sqlc.arg(now),
    last_error = NULL, finished_at = sqlc.arg(now)
WHERE id = sqlc.arg(id);

-- name: RecordDeliveryFailure :exec
-- A NULL next_attempt_at gives up: the delivery is failed.
UPDATE webhook_deliveries SET attempts = attempts + 1, last_attempt_at = sqlc.arg(now)::timestamptz, last_error = sqlc.arg(error),
    status = CASE WHEN sqlc.narg(next_attempt_at)::timestamptz IS NULL THEN 'failed' ELSE 'pending' END,
    next_attempt_at = COALESCE(sqlc.narg(next_attempt_at)::timestamptz, next_attempt_at),
    finished_at = CASE WHEN sqlc.narg(next_attempt_at)::timestamptz IS NULL THEN sqlc.arg(now)::timestamptz END
WHERE id = sqlc.arg(id);

-- name: ListDeliveries :many
SELECT d.*, o.event_type, o.subject FROM webhook_deliveries d JOIN outbox o ON o.id = d.outbox_id
WHERE (sqlc.arg(status)::text = '' OR d.status = sqlc.arg(status))
  AND (sqlc.arg(sink)::text = '' OR d.sink = sqlc.arg(sink))
  AND (sqlc.arg(before)::bigint = 0 OR d.id < sqlc.arg(before))
ORDER BY d.id DESC LIMIT sqlc.arg(max);

-- name: Redeliver :one
-- Queues a delivery again now; its attempt count is kept.
UPDATE webhook_deliveries SET status = 'pending', next_attempt_at = sqlc.arg(now), finished_at = NULL
WHERE id = sqlc.arg(id) RETURNING *;
