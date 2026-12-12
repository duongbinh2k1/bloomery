-- The job role an approval of a protected change counts for (ADR 0040):
-- a task node whose agent changed protected paths under review needs one
-- approval per required role. Empty for approvals of human nodes.

-- +goose Up
ALTER TABLE approvals ADD COLUMN role text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE approvals DROP COLUMN role;
