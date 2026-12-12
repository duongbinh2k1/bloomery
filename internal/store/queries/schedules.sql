-- name: ListScheduledProjects :many
-- Live projects with schedules, with who applied their current revision
-- and when (ADR 0036).
SELECT r.id, r.name, r.spec, rev.created_by, rev.created_at AS revised_at
FROM resources r
JOIN resource_revisions rev ON rev.resource_id = r.id AND rev.generation = r.generation
WHERE r.kind = 'Project' AND r.deleted_at IS NULL AND r.spec -> 'schedules' IS NOT NULL
ORDER BY r.name;

-- name: GetScheduledProject :one
SELECT r.id, r.name, r.spec, rev.created_by, rev.created_at AS revised_at
FROM resources r
JOIN resource_revisions rev ON rev.resource_id = r.id AND rev.generation = r.generation
WHERE r.kind = 'Project' AND r.deleted_at IS NULL AND r.name = sqlc.arg(name);

-- name: LastScheduleFires :many
-- The latest claimed slot of each schedule of a project, with the status
-- of the run it started.
SELECT DISTINCT ON (f.schedule) f.schedule, f.slot, f.outcome, f.run_id, f.detail,
       COALESCE(r.status, '')::text AS run_status
FROM schedule_fires f
LEFT JOIN runs r ON r.id = f.run_id
WHERE f.project_id = sqlc.arg(project_id)
ORDER BY f.schedule, f.slot DESC;

-- name: LastStartedScheduleRun :one
-- The status of the run the schedule started last, for skipping a slot
-- while it is still going.
SELECT f.run_id, r.status
FROM schedule_fires f
JOIN runs r ON r.id = f.run_id
WHERE f.project_id = sqlc.arg(project_id) AND f.schedule = sqlc.arg(schedule) AND f.outcome = 'started'
ORDER BY f.slot DESC
LIMIT 1;

-- name: ClaimScheduleSlot :execrows
-- Claims a slot; zero rows means another replica claimed it first.
INSERT INTO schedule_fires (project_id, schedule, slot, outcome, run_id, detail, created_at)
VALUES (sqlc.arg(project_id), sqlc.arg(schedule), sqlc.arg(slot), sqlc.arg(outcome), sqlc.narg(run_id), sqlc.arg(detail), sqlc.arg(now))
ON CONFLICT DO NOTHING;
