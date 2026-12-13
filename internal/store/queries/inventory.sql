-- name: AIInventory :many
-- The AI named by the task attestations created in [since, until) (ADR
-- 0049): one row per project and item. The DSSE payload is decoded here so
-- a long period is aggregated in the database.
WITH t AS (
    SELECT r.project, a.run_id, a.created_at,
           convert_from(decode(a.envelope->>'payload', 'base64'), 'UTF8')::jsonb -> 'predicate' AS p
    FROM attestations a JOIN runs r ON r.id = a.run_id
    WHERE a.predicate_type = @predicate_type
      AND a.created_at >= @since AND a.created_at < @until
      AND (@project::text = '' OR r.project = @project)
), items AS (
    SELECT t.project, t.run_id, t.created_at, 'harness' AS kind, t.p->>'harness' AS name,
           COALESCE(t.p->>'harnessVersion', '') AS version, '' AS providers, '' AS source
    FROM t WHERE COALESCE(t.p->>'harness', '') <> ''
    UNION ALL
    SELECT t.project, t.run_id, t.created_at, 'model', t.p->>'model', '',
           COALESCE((SELECT string_agg(v, ',' ORDER BY v)
                     FROM jsonb_array_elements_text(CASE jsonb_typeof(t.p->'modelProviders')
                         WHEN 'array' THEN t.p->'modelProviders' ELSE '[]'::jsonb END) v), ''), ''
    FROM t WHERE COALESCE(t.p->>'model', '') <> ''
    UNION ALL
    -- source: where a Skill bundle was fetched from, an MCP server's image
    -- or URL (ADR 0076).
    SELECT t.project, t.run_id, t.created_at, 'skill', s->>'name', COALESCE(s->>'digest', ''), '',
           COALESCE(s->>'source', '')
    FROM t, jsonb_array_elements(CASE jsonb_typeof(t.p->'skills') WHEN 'array' THEN t.p->'skills' ELSE '[]'::jsonb END) s
    UNION ALL
    SELECT t.project, t.run_id, t.created_at, 'mcp', m->>'name', COALESCE(m->>'digest', ''), '',
           COALESCE(m->>'source', '')
    FROM t, jsonb_array_elements(CASE jsonb_typeof(t.p->'mcpServers') WHEN 'array' THEN t.p->'mcpServers' ELSE '[]'::jsonb END) m
)
SELECT items.project::text AS project, items.kind::text AS kind, items.name::text AS name,
       items.version::text AS version, items.providers::text AS providers, items.source::text AS source,
       count(*)::bigint AS tasks, count(DISTINCT items.run_id)::bigint AS runs,
       min(items.created_at)::timestamptz AS first_used, max(items.created_at)::timestamptz AS last_used
FROM items
GROUP BY items.project, items.kind, items.name, items.version, items.providers, items.source
ORDER BY items.project, items.kind, items.name, items.version, items.providers, items.source;

-- name: InventoryApprovals :many
-- Approvals of the Skill bundles and McpServer specs an inventory names.
SELECT 'skill'::text AS kind, scope, name, digest, approved_by, approved_at
FROM skill_approvals WHERE skill_approvals.digest = ANY(@skill_digests::text[])
UNION ALL
SELECT 'mcp'::text, scope, name, digest, approved_by, approved_at
FROM mcp_server_approvals WHERE mcp_server_approvals.digest = ANY(@mcp_digests::text[])
ORDER BY approved_at, scope;
