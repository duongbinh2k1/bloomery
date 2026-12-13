//go:build integration

package runs

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/resource"
)

// A run whose state cannot be read is held (ADR 0067): it still shows,
// other actions are refused, a resume holds it again until the data is
// repaired, then it carries on.
func TestHeldRunResumesAfterRepair(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	v, err := f.svc.StartRun(ctx, "olga", "", "other", "w", nil)
	require.NoError(t, err)
	f.settle(t)
	runID := audit.UUIDString(v.Row.ID)

	f.exec(t, `UPDATE runs SET inputs = '"x"' WHERE id = $1`, runID)
	f.exec(t, `INSERT INTO run_wakeups (run_id, due_at) VALUES ($1, now())`, runID)
	f.settle(t)
	got, err := f.svc.GetRun(ctx, "olga", runID)
	require.NoError(t, err)
	require.Contains(t, got.Row.HeldReason.String, engine.ErrCorruptState.Error(), "the run still shows, with why it is held")
	_, err = f.svc.SendSignal(ctx, "olga", "", runID, "go", nil)
	require.Equal(t, resource.ReasonConflict, code(err), "%v", err)

	_, err = f.svc.ResumeRun(ctx, "olga", runID)
	require.Equal(t, resource.ReasonForbidden, code(err), "resuming needs org-admin")
	_, err = f.svc.ResumeRun(ctx, "root", runID)
	require.NoError(t, err)
	f.settle(t)
	require.Equal(t, 2, f.auditCount(t, "run.held"), "still corrupt: held again")

	f.exec(t, `UPDATE runs SET inputs = '{}' WHERE id = $1`, runID)
	_, err = f.svc.ResumeRun(ctx, "root", runID)
	require.NoError(t, err)
	f.settle(t)
	got, err = f.svc.GetRun(ctx, "olga", runID)
	require.NoError(t, err)
	require.False(t, got.Row.HeldAt.Valid)
	_, err = f.svc.SendSignal(ctx, "olga", "", runID, "go", nil)
	require.NoError(t, err)
	f.settle(t)
	got, err = f.svc.GetRun(ctx, "olga", runID)
	require.NoError(t, err)
	require.Equal(t, string(engine.RunSucceeded), got.Row.Status, "the run carries on where it was held")

	_, err = f.svc.ResumeRun(ctx, "root", runID)
	require.NoError(t, err, "resuming a run that is not held is a no-op")
	require.Equal(t, 2, f.auditCount(t, "run.resume"))
}

// Cancelling a held run releases it, and the engine cancels it before
// stepping the node it could not process (ADR 0067).
func TestCancelHeldRun(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	v, err := f.svc.StartRun(ctx, "olga", "", "other", "w", nil)
	require.NoError(t, err)
	f.settle(t)
	runID := audit.UUIDString(v.Row.ID)
	f.exec(t, `UPDATE node_instances SET node_key = 'ghost' WHERE run_id = $1`, runID)
	f.exec(t, `INSERT INTO run_wakeups (run_id, due_at) VALUES ($1, now())`, runID)
	f.settle(t)
	got, err := f.svc.GetRun(ctx, "olga", runID)
	require.NoError(t, err)
	require.Contains(t, got.Row.HeldReason.String, `node "ghost" is not in the workflow snapshot`)

	_, err = f.svc.CancelRun(ctx, "olga", runID, "stuck")
	require.NoError(t, err)
	f.settle(t)
	got, err = f.svc.GetRun(ctx, "olga", runID)
	require.NoError(t, err)
	require.Equal(t, string(engine.RunCanceled), got.Row.Status)
	require.False(t, got.Row.HeldAt.Valid)

	// A run whose state cannot be read takes the cancel request too; it is
	// held again until the data is repaired, then cancelled.
	v, err = f.svc.StartRun(ctx, "olga", "", "other", "w", nil)
	require.NoError(t, err)
	f.settle(t)
	runID = audit.UUIDString(v.Row.ID)
	f.exec(t, `UPDATE runs SET inputs = '"x"' WHERE id = $1`, runID)
	f.exec(t, `INSERT INTO run_wakeups (run_id, due_at) VALUES ($1, now())`, runID)
	f.settle(t)
	_, err = f.svc.CancelRun(ctx, "olga", runID, "stuck")
	require.NoError(t, err)
	f.settle(t)
	got, err = f.svc.GetRun(ctx, "olga", runID)
	require.NoError(t, err)
	require.True(t, got.Row.HeldAt.Valid, "still unreadable: held again")
	require.True(t, got.Row.CancelRequestedBy.Valid)
	f.exec(t, `UPDATE runs SET inputs = '{}' WHERE id = $1`, runID)
	_, err = f.svc.ResumeRun(ctx, "root", runID)
	require.NoError(t, err)
	f.settle(t)
	got, err = f.svc.GetRun(ctx, "olga", runID)
	require.NoError(t, err)
	require.Equal(t, string(engine.RunCanceled), got.Row.Status)
}

func (f fx) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), f.url)
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.Background()) }()
	_, err = conn.Exec(t.Context(), sql, args...)
	require.NoError(t, err)
}

func (f fx) auditCount(t *testing.T, action string) int {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), f.url)
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.Background()) }()
	var n int
	require.NoError(t, conn.QueryRow(t.Context(), `SELECT count(*) FROM audit_log WHERE action = $1`, action).Scan(&n))
	return n
}
