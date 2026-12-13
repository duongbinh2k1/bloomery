//go:build integration

package runnerapi

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
	scmlocal "github.com/duongbinh2k1/bloomery/plugins/scm-local"
)

// revocableSCM is the local provider with tokens that have an ID and can
// be revoked, like GitLab project access tokens (ADR 0070).
type revocableSCM struct {
	scm.Provider
	ttl time.Duration
	mu  sync.Mutex
	seq int
	// live is every token not revoked, by ID.
	live map[string]bool
	// failRevokes fails the next revocations; notHeld answers
	// ErrTokenNotHeld while set.
	failRevokes int
	notHeld     bool
}

func newRevocableSCM(ttl time.Duration) *revocableSCM {
	return &revocableSCM{Provider: scmlocal.New(scmlocal.Config{}), ttl: ttl, live: map[string]bool{}}
}

func (p *revocableSCM) resolve(name string) (scm.Provider, error) {
	if name != scmlocal.Name {
		return nil, fmt.Errorf("unknown scm %q", name)
	}
	return p, nil
}

func (p *revocableSCM) IssueToken(context.Context, scm.RepoRef, scm.TokenScope) (scm.Token, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seq++
	id := strconv.Itoa(p.seq)
	p.live[id] = true
	return scm.Token{Value: "secret-" + id, ID: id, ExpiresAt: time.Now().Add(p.ttl)}, nil
}

func (p *revocableSCM) RevokeToken(_ context.Context, _ scm.RepoRef, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case p.notHeld:
		return fmt.Errorf("token %s: %w", id, scm.ErrTokenNotHeld)
	case p.failRevokes > 0:
		p.failRevokes--
		return fmt.Errorf("token %s: SCM unavailable", id)
	}
	delete(p.live, id)
	return nil
}

func (p *revocableSCM) set(f func(*revocableSCM)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f(p)
}

// liveTokens returns the IDs of the tokens not revoked, sorted.
func (p *revocableSCM) liveTokens() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := []string{}
	for id := range p.live {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

func scmTokenFixture(t *testing.T, lease time.Duration) (fx, *revocableSCM) {
	t.Helper()
	f := setup(t, Options{PollInterval: 20 * time.Millisecond, Lease: lease})
	p := newRevocableSCM(time.Hour)
	f.svc.scm = p.resolve
	return f, p
}

// expireLease lets a lease of lease d expire and requeues its task.
func expireLease(t *testing.T, f fx, d time.Duration) {
	t.Helper()
	time.Sleep(d + 200*time.Millisecond)
	swept, err := f.eng.Sweep(t.Context())
	require.NoError(t, err)
	require.Equal(t, 1, swept)
}

// A token whose lease expired is revoked even though no runner completes
// the task; a failed revoke is retried; a live lease's token is untouched
// (ADR 0070).
func TestExpiredLeaseSCMTokenIsRevoked(t *testing.T) {
	const lease = 500 * time.Millisecond
	f, p := scmTokenFixture(t, lease)
	ctx := t.Context()
	r1 := f.register(t, "r1")
	_, err := f.runs.StartRun(ctx, "cody", "", "code", "build", nil)
	require.NoError(t, err)
	f.settle(t)
	l, err := f.svc.Lease(ctx, r1, 0)
	require.NoError(t, err)
	require.Equal(t, "1", l.SCMToken.ID)
	rows, err := f.st.Queries().ListTaskSCMTokens(ctx, l.Task.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, l.Task.LeaseID, rows[0].LeaseID, "the token is recorded with its lease")
	require.Equal(t, scmlocal.Name, rows[0].Provider)
	n, err := f.svc.RevokeEndedLeaseSCMTokens(ctx)
	require.NoError(t, err)
	require.Zero(t, n, "a live lease keeps its token")
	require.Equal(t, []string{"1"}, p.liveTokens())

	expireLease(t, f, lease)
	p.set(func(p *revocableSCM) { p.failRevokes = 1 })
	n, err = f.svc.RevokeEndedLeaseSCMTokens(ctx)
	require.ErrorContains(t, err, "SCM unavailable")
	require.Zero(t, n)
	require.Equal(t, []string{"1"}, p.liveTokens(), "a failed revoke leaves the token to the next step")
	rows, err = f.st.Queries().ListTaskSCMTokens(ctx, l.Task.ID)
	require.NoError(t, err)
	require.True(t, rows[0].AttemptedAt.Valid, "the failed attempt is recorded")
	require.False(t, rows[0].RevokedAt.Valid)

	n, err = f.svc.RevokeEndedLeaseSCMTokens(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Empty(t, p.liveTokens(), "the requeued task's token is revoked")
	rows, err = f.st.Queries().ListTaskSCMTokens(ctx, l.Task.ID)
	require.NoError(t, err)
	require.True(t, rows[0].RevokedAt.Valid)
	n, err = f.svc.RevokeEndedLeaseSCMTokens(ctx)
	require.NoError(t, err)
	require.Zero(t, n, "a revoked token is not tried again")
}

// A new lease revokes the previous lease's token at once; one it failed to
// revoke is revoked by the upkeep step. The new lease's token stays live
// (ADR 0070).
func TestNewLeaseRevokesPreviousSCMToken(t *testing.T) {
	const lease = 500 * time.Millisecond
	f, p := scmTokenFixture(t, lease)
	ctx := t.Context()
	r1, r2, r3 := f.register(t, "r1"), f.register(t, "r2"), f.register(t, "r3")
	_, err := f.runs.StartRun(ctx, "cody", "", "code", "build", nil)
	require.NoError(t, err)
	f.settle(t)
	l1, err := f.svc.Lease(ctx, r1, 0)
	require.NoError(t, err)
	expireLease(t, f, lease)
	f.settle(t)
	l2, err := f.svc.Lease(ctx, r2, time.Second)
	require.NoError(t, err)
	require.Equal(t, l1.Task.ID, l2.Task.ID)
	require.Equal(t, []string{l2.SCMToken.ID}, p.liveTokens(), "the new lease revoked the previous token")

	expireLease(t, f, lease)
	f.settle(t)
	p.set(func(p *revocableSCM) { p.failRevokes = 1 })
	l3, err := f.svc.Lease(ctx, r3, time.Second)
	require.NoError(t, err)
	require.Equal(t, l1.Task.ID, l3.Task.ID)
	require.ElementsMatch(t, []string{l2.SCMToken.ID, l3.SCMToken.ID}, p.liveTokens(), "the new lease could not revoke the old token")
	n, err := f.svc.RevokeEndedLeaseSCMTokens(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n, "the old lease's token is due: the task holds another lease")
	require.Equal(t, []string{l3.SCMToken.ID}, p.liveTokens(), "the live token is the new lease's")
}

// Cancelling a run revokes its running task's token; a token past its
// expiry is not tried (ADR 0070).
func TestCanceledRunSCMTokenIsRevoked(t *testing.T) {
	f, p := scmTokenFixture(t, time.Minute)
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
	n, err := f.svc.RevokeEndedLeaseSCMTokens(ctx)
	require.NoError(t, err)
	require.Zero(t, n, "a token past its expiry is not tried: the SCM refuses it already")
	require.Equal(t, []string{l.SCMToken.ID}, p.liveTokens())
	f.svc.now = now
	n, err = f.svc.RevokeEndedLeaseSCMTokens(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Empty(t, p.liveTokens())
}

// CompleteTask revokes the lease's token at once (ADR 0070).
func TestCompletedTaskSCMTokenIsRevoked(t *testing.T) {
	f, p := scmTokenFixture(t, time.Minute)
	ctx := t.Context()
	r1 := f.register(t, "r1")
	v, err := f.runs.StartRun(ctx, "cody", "", "code", "build", nil)
	require.NoError(t, err)
	f.settle(t)
	l, err := f.svc.Lease(ctx, r1, 0)
	require.NoError(t, err)
	require.Equal(t, []string{l.SCMToken.ID}, p.liveTokens())
	commit := f.pushRunBranch(t, v.Row.Branch)
	res := signResult(t, r1, l, Result{Succeeded: true, Commit: commit, Branch: v.Row.Branch}, nil)
	_, err = f.svc.Complete(ctx, r1, audit.UUIDString(l.Task.ID), l.LeaseID, "k1", l.JobSpecHash, res)
	require.NoError(t, err)
	require.Empty(t, p.liveTokens(), "the token is revoked once the task completes")
	rows, err := f.st.Queries().ListTaskSCMTokens(ctx, l.Task.ID)
	require.NoError(t, err)
	require.True(t, rows[0].RevokedAt.Valid)
}

// A token another replica issued is left to that replica: it is not an
// error, and it is tried again (ADR 0070).
func TestSCMTokenHeldByAnotherReplica(t *testing.T) {
	f, p := scmTokenFixture(t, time.Minute)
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
	p.set(func(p *revocableSCM) { p.notHeld = true })
	n, err := f.svc.RevokeEndedLeaseSCMTokens(ctx)
	require.NoError(t, err, "not an error: the replica that issued it revokes it")
	require.Zero(t, n)
	rows, err := f.st.Queries().ListTaskSCMTokens(ctx, l.Task.ID)
	require.NoError(t, err)
	require.True(t, rows[0].AttemptedAt.Valid)
	require.False(t, rows[0].RevokedAt.Valid)
	p.set(func(p *revocableSCM) { p.notHeld = false })
	n, err = f.svc.RevokeEndedLeaseSCMTokens(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Empty(t, p.liveTokens())
}

// The upkeep loop revokes SCM tokens on a server without a gateway, and a
// token without an ID is not recorded (ADR 0070).
func TestLeaseUpkeepWithoutGateway(t *testing.T) {
	f, p := scmTokenFixture(t, time.Minute)
	ctx := t.Context()
	r1 := f.register(t, "r1")
	v, err := f.runs.StartRun(ctx, "cody", "", "code", "build", nil)
	require.NoError(t, err)
	f.settle(t)
	_, err = f.svc.Lease(ctx, r1, 0)
	require.NoError(t, err)
	_, err = f.runs.CancelRun(ctx, "cody", audit.UUIDString(v.Row.ID), "stop")
	require.NoError(t, err)
	f.settle(t)

	upkeepCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { f.svc.RunLeaseUpkeep(upkeepCtx, 20*time.Millisecond); close(done) }()
	require.Eventually(t, func() bool { return len(p.liveTokens()) == 0 }, 5*time.Second, 20*time.Millisecond)
	stop()
	<-done

	g := setup(t, Options{PollInterval: 20 * time.Millisecond})
	r := g.register(t, "r1")
	_, err = g.runs.StartRun(ctx, "cody", "", "code", "build", nil)
	require.NoError(t, err)
	g.settle(t)
	l, err := g.svc.Lease(ctx, r, 0)
	require.NoError(t, err)
	require.Empty(t, l.SCMToken.ID, "the local provider's token has no ID")
	rows, err := g.st.Queries().ListTaskSCMTokens(ctx, l.Task.ID)
	require.NoError(t, err)
	require.Empty(t, rows, "nothing to revoke, nothing recorded")
}
