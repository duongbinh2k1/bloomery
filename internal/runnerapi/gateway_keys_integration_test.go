//go:build integration

package runnerapi

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	gatewaylitellm "github.com/duongbinh2k1/bloomery/plugins/gateway-litellm"
	"github.com/duongbinh2k1/bloomery/plugins/gateway-litellm/litellmtest"
)

func gatewayFixture(t *testing.T, lease time.Duration) (fx, *litellmtest.Fake) {
	t.Helper()
	fake := litellmtest.New("m")
	t.Cleanup(fake.Close)
	t.Setenv("TEST_LITELLM_KEY", "m")
	gw, err := gatewaylitellm.New(t.Context(), gatewaylitellm.Config{URL: fake.URL, MasterKeyEnv: "TEST_LITELLM_KEY"}, plugin.Host{})
	require.NoError(t, err)
	return setup(t, Options{PollInterval: 20 * time.Millisecond, Lease: lease, Gateway: gw}), fake
}

// A key whose lease expired is revoked even though no runner completes
// the task; a failed revoke is retried; the next lease's key stays live
// (ADR 0068).
func TestExpiredLeaseKeyIsRevoked(t *testing.T) {
	f, fake := gatewayFixture(t, 500*time.Millisecond)
	ctx := t.Context()
	r1, r2 := f.register(t, "r1"), f.register(t, "r2")
	_, err := f.runs.StartRun(ctx, "cody", "", "code", "build", nil)
	require.NoError(t, err)
	f.settle(t)
	l1, err := f.svc.Lease(ctx, r1, 0)
	require.NoError(t, err)
	n, err := f.svc.RevokeEndedLeaseKeys(ctx)
	require.NoError(t, err)
	require.Zero(t, n, "a live lease keeps its key")

	time.Sleep(700 * time.Millisecond)
	swept, err := f.eng.Sweep(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, swept)
	fake.FailNext = 1
	n, err = f.svc.RevokeEndedLeaseKeys(ctx)
	require.Error(t, err)
	require.Zero(t, n)
	require.Len(t, fake.Keys(), 1, "a failed revoke leaves the key to the next step")
	n, err = f.svc.RevokeEndedLeaseKeys(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Empty(t, fake.Keys(), "the requeued task's key is revoked")
	n, err = f.svc.RevokeEndedLeaseKeys(ctx)
	require.NoError(t, err)
	require.Zero(t, n, "a revoked key is not tried again")

	f.settle(t)
	l2, err := f.svc.Lease(ctx, r2, time.Second)
	require.NoError(t, err)
	require.Equal(t, l1.Task.ID, l2.Task.ID)
	n, err = f.svc.RevokeEndedLeaseKeys(ctx)
	require.NoError(t, err)
	require.Zero(t, n)
	require.Len(t, fake.Keys(), 1, "the new lease's key stays live")
}

// A key the new lease failed to revoke is revoked by the upkeep step: the
// task holds another lease now (ADR 0068).
func TestReleasedKeyIsRevokedLater(t *testing.T) {
	f, fake := gatewayFixture(t, 500*time.Millisecond)
	ctx := t.Context()
	r1, r2 := f.register(t, "r1"), f.register(t, "r2")
	_, err := f.runs.StartRun(ctx, "cody", "", "code", "build", nil)
	require.NoError(t, err)
	f.settle(t)
	l1, err := f.svc.Lease(ctx, r1, 0)
	require.NoError(t, err)
	time.Sleep(700 * time.Millisecond)
	_, err = f.eng.Sweep(ctx)
	require.NoError(t, err)
	f.settle(t)
	fake.FailDeletes = 1
	l2, err := f.svc.Lease(ctx, r2, time.Second)
	require.NoError(t, err)
	require.Equal(t, l1.Task.ID, l2.Task.ID)
	require.Len(t, fake.Keys(), 2, "the new lease could not revoke the old key")

	n, err := f.svc.RevokeEndedLeaseKeys(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n, "the old lease's key is due: the task holds another lease")
	keys := fake.Keys()
	require.Len(t, keys, 1)
	stored, err := f.st.Queries().GetTask(ctx, l2.Task.ID)
	require.NoError(t, err)
	require.Equal(t, stored.GatewayKeyID.String, keys[0].Token, "the live key is the new lease's")
}

// Cancelling a run revokes its running task's key (ADR 0068).
func TestCanceledTaskKeyIsRevoked(t *testing.T) {
	f, fake := gatewayFixture(t, time.Minute)
	ctx := t.Context()
	r1 := f.register(t, "r1")
	v, err := f.runs.StartRun(ctx, "cody", "", "code", "build", nil)
	require.NoError(t, err)
	f.settle(t)
	l, err := f.svc.Lease(ctx, r1, 0)
	require.NoError(t, err)
	_, err = f.runs.CancelRun(ctx, "cody", audit.UUIDString(v.Row.ID), "stop")
	require.NoError(t, err)
	f.settle(t)
	task, err := f.st.Queries().GetTask(ctx, l.Task.ID)
	require.NoError(t, err)
	require.Equal(t, string(engine.TaskCanceled), task.Status)
	now := f.svc.now
	f.svc.now = func() time.Time { return now().Add(2 * time.Hour) }
	n, err := f.svc.RevokeEndedLeaseKeys(ctx)
	require.NoError(t, err)
	require.Zero(t, n, "a key past its expiry is not tried: the gateway refuses it already")
	f.svc.now = now
	n, err = f.svc.RevokeEndedLeaseKeys(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Empty(t, fake.Keys())
}
