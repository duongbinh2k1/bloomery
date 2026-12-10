-- Migrations are forward-only: there is no Down section, and a merged
-- migration is never edited. Add a new numbered file instead.

-- +goose Up

-- One live Organization per installation (DESIGN §6.1).
CREATE UNIQUE INDEX resources_single_organization_idx
    ON resources ((true)) WHERE kind = 'Organization' AND deleted_at IS NULL;

-- Project names are global: scopes refer to a project as project/<name>.
CREATE UNIQUE INDEX resources_project_name_idx
    ON resources (name) WHERE kind = 'Project' AND deleted_at IS NULL;

-- Lookups of live resources by kind and scope (children, policy layers).
CREATE INDEX resources_live_kind_scope_idx
    ON resources (kind, scope, name) WHERE deleted_at IS NULL;
CREATE INDEX resources_live_scope_idx
    ON resources (scope text_pattern_ops) WHERE deleted_at IS NULL;
