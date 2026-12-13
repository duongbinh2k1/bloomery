-- Retention (ADR 0071). Each query deletes at most max of the oldest rows
-- past cutoff. FOR UPDATE SKIP LOCKED lets replicas prune concurrently
-- without waiting on each other or on writers; every replica counts only
-- the rows it deleted.

-- name: PruneDeliveries :execrows
-- Finished deliveries: succeeded or given up. Pending ones, including
-- those queued again by an operator, are kept.
DELETE FROM webhook_deliveries WHERE id IN (
    SELECT d.id FROM webhook_deliveries d
    WHERE d.status <> 'pending' AND d.finished_at < sqlc.arg(cutoff)
    ORDER BY d.finished_at
    LIMIT sqlc.arg(max)
    FOR UPDATE SKIP LOCKED);

-- name: PruneOutbox :execrows
-- Dispatched events none of whose deliveries remain: a dispatched row
-- never gets new deliveries, and an undispatched one is never deleted.
DELETE FROM outbox WHERE id IN (
    SELECT o.id FROM outbox o
    WHERE o.dispatched_at < sqlc.arg(cutoff)
      AND NOT EXISTS (SELECT 1 FROM webhook_deliveries d WHERE d.outbox_id = o.id)
    ORDER BY o.dispatched_at
    LIMIT sqlc.arg(max)
    FOR UPDATE SKIP LOCKED);

-- name: PruneIdempotencyKeys :execrows
-- Keys older than any retry with them can be: a retry after that is a new
-- request.
DELETE FROM idempotency_keys WHERE (actor, method, key) IN (
    SELECT k.actor, k.method, k.key FROM idempotency_keys k
    WHERE k.created_at < sqlc.arg(cutoff)
    ORDER BY k.created_at
    LIMIT sqlc.arg(max)
    FOR UPDATE SKIP LOCKED);
