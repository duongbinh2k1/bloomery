-- Reviewer attention (ADR 0059): when a visit started waiting for
-- approval, which starts the clock of approval.minReviewSeconds and of the
-- approvers' time to decide, and an index for each approver's decisions in
-- time order.
-- Migrations are forward-only: there is no Down section, and a merged
-- migration is never edited. Add a new numbered file instead.

-- +goose Up

ALTER TABLE node_instances ADD COLUMN waiting_since timestamptz;

-- Earlier visits: a human node starts when it starts waiting; a task node
-- reviewed for protected changes (ADR 0040) waits from the end of its last
-- task, the closest time recorded.
UPDATE node_instances SET waiting_since = started_at
WHERE type = 'human' AND started_at IS NOT NULL;

UPDATE node_instances n SET waiting_since = t.finished_at
FROM (SELECT node_id, max(finished_at) AS finished_at FROM tasks GROUP BY node_id) t
WHERE t.node_id = n.id AND n.type <> 'human' AND t.finished_at IS NOT NULL
  AND (n.status = 'waiting_approval' OR EXISTS (SELECT 1 FROM approvals a WHERE a.node_id = n.id));

CREATE INDEX approvals_user_time_idx ON approvals (user_id, created_at);
