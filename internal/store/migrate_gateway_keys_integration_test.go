//go:build integration

package store

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/devenv/pgtest"
)

// Migration 0034 (ADR 0069) moves pending task settlements to their keys
// and makes keys of leases that ended without completing due at once.
func TestMigrateGatewayKeySpend(t *testing.T) {
	ctx := t.Context()
	url := pgtest.Start(t)
	require.NoError(t, withMigrator(ctx, url, func(p *goose.Provider) error {
		_, err := p.UpTo(ctx, 33)
		return err
	}))
	conn, err := pgx.Connect(ctx, url)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	exec := func(sql string, args ...any) {
		t.Helper()
		_, err := conn.Exec(ctx, sql, args...)
		require.NoError(t, err, sql)
	}
	exec(`SET session_replication_role = replica`) // rows without their resources
	exec(`INSERT INTO runs (id, org_id, project_id, project, workflow, workflow_rev_id, snapshot, status, triggered_by, branch, created_at)
	      VALUES ('00000000-0000-0000-0000-000000000001', gen_random_uuid(), gen_random_uuid(), 'p', 'w', gen_random_uuid(), '{}', 'running', 'u', 'b', now())`)
	exec(`INSERT INTO node_instances (id, run_id, node_key, visit, type, status, triggered_by, ready_at)
	      VALUES ('00000000-0000-0000-0000-000000000002', '00000000-0000-0000-0000-000000000001', 'impl', 1, 'agent', 'running', 'u', now())`)
	task := func(id, status, lease, key string, cost float64, completed, settling bool) {
		t.Helper()
		exec(`INSERT INTO tasks (id, node_id, run_id, kind, status, jobspec, jobspec_digest, attempt, idempotency_key, created_at,
		        lease_id, gateway_key_id, cost_usd, complete_key, finished_at, usage_settles_at)
		      VALUES ($1::uuid, '00000000-0000-0000-0000-000000000002', '00000000-0000-0000-0000-000000000001', 'agent', $2::text, '{}', decode(repeat('00', 32), 'hex'), 1, $1::text, now(),
		        $3, $4, $5, CASE WHEN $6 THEN 'k' END, CASE WHEN $2::text NOT IN ('leased', 'running') THEN now() END,
		        CASE WHEN $7 THEN now() + interval '1 minute' END)`, id, status, lease, key, cost, completed, settling)
	}
	// Completed, still settling, its key not copied by 0033's window.
	task("00000000-0000-0000-0000-00000000000a", "succeeded", "00000000-0000-0000-0000-0000000000aa", "settling", 0.4, true, true)
	// Cancelled with a live key: copied by 0033 as due for revocation.
	task("00000000-0000-0000-0000-00000000000b", "canceled", "00000000-0000-0000-0000-0000000000bb", "ended", 0, false, false)
	// Running: its key stays live and uncharged.
	task("00000000-0000-0000-0000-00000000000c", "running", "00000000-0000-0000-0000-0000000000cc", "live", 0, false, false)
	exec(`DELETE FROM gateway_keys WHERE key_id = 'settling'`)
	exec(`INSERT INTO gateway_keys (key_id, task_id, lease_id, issued_at, expires_at)
	      SELECT gateway_key_id, id, lease_id, now(), now() + interval '1 hour' FROM tasks WHERE gateway_key_id IN ('ended', 'live')`)
	exec(`SET session_replication_role = DEFAULT`)

	_, err = MigrateUp(ctx, url)
	require.NoError(t, err)
	type key struct {
		charged          float64
		ended, settles   bool
		settlesLaterThan bool
	}
	read := func(id string) key {
		t.Helper()
		var k key
		require.NoError(t, conn.QueryRow(ctx, `SELECT charged_usd::float8, ended_at IS NOT NULL, settles_at IS NOT NULL,
		    coalesce(settles_at > now(), false) FROM gateway_keys WHERE key_id = $1`, id).Scan(&k.charged, &k.ended, &k.settles, &k.settlesLaterThan))
		return k
	}
	require.Equal(t, key{charged: 0.4, ended: true, settles: true, settlesLaterThan: true}, read("settling"),
		"a pending settlement moves to its key, charged the task's cost")
	require.Equal(t, key{ended: true, settles: true}, read("ended"), "an ended lease's key is due now")
	require.Equal(t, key{}, read("live"), "a live lease's key is left alone")
	var cols int
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
	    WHERE table_name = 'tasks' AND column_name = 'usage_settles_at'`).Scan(&cols))
	require.Zero(t, cols)
}
