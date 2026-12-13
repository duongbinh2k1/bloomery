-- Gateway keys (ADR 0068): every key the server issues for a lease, so a
-- key is revoked when its lease ends even if no runner completes the task.
-- Migrations are forward-only: there is no Down section, and a merged
-- migration is never edited. Add a new numbered file instead.

-- +goose Up

CREATE TABLE gateway_keys (
    key_id     text        PRIMARY KEY,
    task_id    uuid        NOT NULL REFERENCES tasks (id),
    -- NULL only for keys copied in below from tasks already requeued.
    lease_id   uuid,
    issued_at  timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    revoked_at timestamptz
);

CREATE INDEX gateway_keys_live ON gateway_keys (issued_at) WHERE revoked_at IS NULL;
CREATE INDEX gateway_keys_task ON gateway_keys (task_id);

INSERT INTO gateway_keys (key_id, task_id, lease_id, issued_at, expires_at)
SELECT gateway_key_id, id, lease_id, now(), now() + interval '1 day'
FROM tasks
WHERE gateway_key_id IS NOT NULL
  AND (status IN ('queued', 'leased', 'running') OR finished_at > now() - interval '1 day')
ON CONFLICT (key_id) DO NOTHING;
