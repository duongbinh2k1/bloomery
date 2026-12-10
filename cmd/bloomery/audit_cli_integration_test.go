//go:build integration

package main

import (
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

// M5 DoD 2: `bloomery audit verify` detects a row edited directly in the
// database by a superuser, who has to switch the append-only trigger off.
func TestAuditVerifyDetectsEditedRow(t *testing.T) {
	var dbURL string
	server, _ := startServerWith(t, func(sc *serveConfig) {
		dbURL = sc.DatabaseURL
		sc.CheckpointInterval = 50 * time.Millisecond
	})
	t.Setenv("BLOOMERY_SERVER", server)
	mustCLI(t, "apply", "-f", "../../examples/")

	var out string
	require.Eventually(t, func() bool {
		out = mustCLI(t, "audit", "verify")
		return !regexp.MustCompile(`, 0 signed checkpoints`).MatchString(out)
	}, 10*time.Second, 100*time.Millisecond, "the server signs checkpoints")
	require.Regexp(t, `audit chain ok: \d+ entries, [1-9]\d* signed checkpoints`, out)

	conn, err := pgx.Connect(t.Context(), dbURL)
	require.NoError(t, err)
	defer func() { _ = conn.Close(t.Context()) }()
	var victim int64
	require.NoError(t, conn.QueryRow(t.Context(), `SELECT min(id) + 1 FROM audit_log`).Scan(&victim))
	_, err = conn.Exec(t.Context(), `UPDATE audit_log SET actor = 'mallory' WHERE id = $1`, victim)
	require.ErrorContains(t, err, "append-only", "the application cannot edit the log")
	_, err = conn.Exec(t.Context(), `SET session_replication_role = replica`)
	require.NoError(t, err)
	_, err = conn.Exec(t.Context(), `UPDATE audit_log SET actor = 'mallory' WHERE id = $1`, victim)
	require.NoError(t, err)

	out, err = runCLI(t, "audit", "verify")
	require.ErrorContains(t, err, "audit chain broken at entry "+strconv.FormatInt(victim, 10), out)
	require.ErrorContains(t, err, "hash does not match the entry's content")
}
