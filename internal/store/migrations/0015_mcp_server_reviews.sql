-- Approvals of McpServer specs (ADR 0027). An McpServer is usable when the
-- digest of its current spec (owners and description left out) has an
-- approval at its scope. Migrations are forward-only: there is no Down section.

-- +goose Up
CREATE TABLE mcp_server_approvals (
    scope       text        NOT NULL,
    name        text        NOT NULL,
    digest      text        NOT NULL,
    approved_by text        NOT NULL,
    approved_at timestamptz NOT NULL,
    PRIMARY KEY (scope, name, digest)
);
