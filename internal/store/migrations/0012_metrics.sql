-- Process metrics (DESIGN §22.2): merged merge requests and two views the
-- metrics queries filter by project, workflow, pack and time.
-- Migrations are forward-only: there is no Down section, and a merged
-- migration is never edited. Add a new numbered file instead.

-- +goose Up

ALTER TABLE merge_requests ADD COLUMN merged_at timestamptz;
CREATE INDEX merge_requests_external_idx ON merge_requests (provider, external_id);

-- Top-level runs with the packs of their frozen snapshot and whether a
-- merge request they opened was merged (accepted).
CREATE VIEW metric_runs AS
SELECT r.id, r.project, r.workflow, r.status, r.cost_usd, r.created_at, r.finished_at,
       ARRAY(SELECT jsonb_array_elements_text(CASE WHEN jsonb_typeof(r.snapshot->'packs') = 'array'
                                                   THEN r.snapshot->'packs' ELSE '[]'::jsonb END))::text[] AS packs,
       EXISTS (SELECT 1 FROM merge_requests m WHERE m.run_id = r.id AND m.merged_at IS NOT NULL) AS accepted
FROM runs r
WHERE r.parent_run_id IS NULL;

-- One row per node activation group (a node key, or a foreach item of it,
-- across its visits) of the runs above.
CREATE VIEW metric_node_groups AS
SELECT n.run_id, n.node_key, n.item_index, min(n.type) AS type,
       max(n.visit) AS visits,
       bool_or(n.visit = 1 AND n.status = 'succeeded') AS first_succeeded,
       bool_or(n.status IN ('succeeded', 'failed', 'rejected')) AS finished,
       bool_or(n.status = 'succeeded' AND n.feedback = '' AND n.budget_usd IS NULL) AS untouched_success,
       bool_or(n.status = 'succeeded') AS succeeded
FROM node_instances n
JOIN runs r ON r.id = n.run_id AND r.parent_run_id IS NULL
GROUP BY n.run_id, n.node_key, n.item_index;
