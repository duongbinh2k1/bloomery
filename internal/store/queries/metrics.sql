-- name: MarkMergeRequestMerged :many
-- Records that a project's merge request was merged; returns the rows changed.
UPDATE merge_requests m SET merged_at = @merged_at
FROM runs r
WHERE r.id = m.run_id AND r.project = @project AND m.provider = @provider
  AND m.external_id = @external_id AND m.merged_at IS NULL
RETURNING m.id, m.run_id, m.url;

-- name: ProcessMetrics :one
-- Raw counts and medians for DESIGN §22.2; ratios are computed by the caller.
WITH r AS (
    SELECT * FROM metric_runs
    WHERE (@project::text = '' OR metric_runs.project = @project)
      AND (@workflow::text = '' OR metric_runs.workflow = @workflow)
      AND (@pack::text = '' OR @pack = ANY (metric_runs.packs))
      AND metric_runs.created_at >= @since AND metric_runs.created_at < @until
), g AS (
    SELECT g.* FROM metric_node_groups g JOIN r ON r.id = g.run_id
), h AS (
    SELECT extract(epoch FROM n.finished_at - n.started_at)::float8 AS wait
    FROM node_instances n JOIN r ON r.id = n.run_id
    WHERE n.type = 'human' AND n.status IN ('succeeded', 'rejected')
      AND n.started_at IS NOT NULL AND n.finished_at IS NOT NULL
)
SELECT
    (SELECT count(*) FROM r)::bigint AS runs,
    (SELECT count(*) FROM r WHERE r.status = 'succeeded')::bigint AS succeeded_runs,
    COALESCE((SELECT percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM r.finished_at - r.created_at))
              FROM r WHERE r.status = 'succeeded' AND r.finished_at IS NOT NULL), 0)::float8 AS lead_time_median,
    (SELECT count(*) FROM r WHERE r.accepted)::bigint AS accepted_runs,
    COALESCE((SELECT sum(r.cost_usd) FROM r), 0)::float8 AS total_cost,
    (SELECT count(*) FROM g WHERE g.type = 'agent' AND g.finished)::bigint AS agent_groups,
    (SELECT count(*) FROM g WHERE g.type = 'agent' AND g.finished AND g.first_succeeded AND g.visits = 1)::bigint AS agent_first_pass,
    (SELECT count(*) FROM g WHERE g.visits > 1)::bigint AS looped_groups,
    COALESCE((SELECT sum(g.visits - 1) FROM g WHERE g.visits > 1), 0)::bigint AS looped_extra,
    (SELECT count(*) FROM h)::bigint AS decided_human,
    COALESCE((SELECT percentile_cont(0.5) WITHIN GROUP (ORDER BY h.wait) FROM h), 0)::float8 AS approval_wait_median,
    (SELECT count(*) FROM g WHERE g.type <> 'human' AND g.succeeded)::bigint AS auto_total,
    (SELECT count(*) FROM g WHERE g.type <> 'human' AND g.untouched_success)::bigint AS auto_count;
