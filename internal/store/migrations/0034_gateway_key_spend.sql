-- Gateway key spend (ADR 0069): every lease's key is charged to its task,
-- not only the completing lease's, so settling moves from tasks to keys.
-- Migrations are forward-only: there is no Down section, and a merged
-- migration is never edited. Add a new numbered file instead.

-- +goose Up

ALTER TABLE gateway_keys
    ADD COLUMN charged_usd numeric NOT NULL DEFAULT 0,
    ADD COLUMN ended_at    timestamptz,
    ADD COLUMN settles_at  timestamptz;

CREATE INDEX gateway_keys_settles_at ON gateway_keys (settles_at) WHERE settles_at IS NOT NULL;

-- Keys of tasks still settling that 0033 did not copy.
INSERT INTO gateway_keys (key_id, task_id, lease_id, issued_at, expires_at, revoked_at)
SELECT gateway_key_id, id, lease_id, finished_at, finished_at + interval '1 day', finished_at
FROM tasks
WHERE gateway_key_id IS NOT NULL AND usage_settles_at IS NOT NULL
ON CONFLICT (key_id) DO NOTHING;

-- The completing lease's key was charged the task's cost.
UPDATE gateway_keys k
SET charged_usd = coalesce(t.cost_usd, 0), ended_at = t.finished_at, settles_at = t.usage_settles_at
FROM tasks t
WHERE t.gateway_key_id = k.key_id AND t.complete_key IS NOT NULL AND k.lease_id = t.lease_id;

-- Keys whose lease ended without completing were never charged.
UPDATE gateway_keys k
SET ended_at = coalesce(k.revoked_at, now()), settles_at = now()
FROM tasks t
WHERE t.id = k.task_id AND k.ended_at IS NULL
  AND (t.lease_id IS DISTINCT FROM k.lease_id OR t.status NOT IN ('leased', 'running'));

ALTER TABLE tasks DROP COLUMN usage_settles_at;
