-- Signed audit checkpoints and append-only audit tables (DESIGN §20).
-- Migrations are forward-only: there is no Down section, and a merged
-- migration is never edited. Add a new numbered file instead.

-- +goose Up

CREATE TABLE audit_checkpoints (
    id          bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id      uuid        NOT NULL,
    last_id     bigint      NOT NULL,
    last_hash   bytea       NOT NULL CHECK (octet_length(last_hash) = 32),
    key_id      text        NOT NULL,
    -- DSSE envelope over {orgId, lastId, lastHash, at}.
    envelope    jsonb       NOT NULL,
    created_at  timestamptz NOT NULL
);
CREATE INDEX audit_checkpoints_org_idx ON audit_checkpoints (org_id, id);

-- Rows of the audit tables are never changed or removed. The application
-- role loses the privileges, and a trigger refuses the statements even for
-- the table owner. Only a superuser can get around both (and the hash chain
-- and checkpoints then show it).
-- +goose StatementBegin
CREATE FUNCTION bloomery_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION '% is append-only', TG_TABLE_NAME USING ERRCODE = 'insufficient_privilege';
END
$$;
-- +goose StatementEnd

CREATE TRIGGER audit_log_append_only BEFORE UPDATE OR DELETE ON audit_log
    FOR EACH ROW EXECUTE FUNCTION bloomery_append_only();
CREATE TRIGGER audit_log_no_truncate BEFORE TRUNCATE ON audit_log
    FOR EACH STATEMENT EXECUTE FUNCTION bloomery_append_only();
CREATE TRIGGER audit_checkpoints_append_only BEFORE UPDATE OR DELETE ON audit_checkpoints
    FOR EACH ROW EXECUTE FUNCTION bloomery_append_only();
CREATE TRIGGER audit_checkpoints_no_truncate BEFORE TRUNCATE ON audit_checkpoints
    FOR EACH STATEMENT EXECUTE FUNCTION bloomery_append_only();

REVOKE UPDATE, DELETE, TRUNCATE ON audit_log, audit_checkpoints FROM PUBLIC;
REVOKE UPDATE, DELETE, TRUNCATE ON audit_log, audit_checkpoints FROM CURRENT_USER;
