//go:build integration

package runs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/attest"
	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
	signerfile "github.com/duongbinh2k1/bloomery/plugins/signer-file"
)

// statusSCM records the statuses set through it and answers each call
// with the next of errs (nil once they run out).
type statusSCM struct {
	scm.Provider
	mu   sync.Mutex
	errs []error
	got  []scm.CommitStatus
	repo []scm.RepoRef
}

func (s *statusSCM) SetCommitStatus(_ context.Context, repo scm.RepoRef, st scm.CommitStatus) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.got, s.repo = append(s.got, st), append(s.repo, repo)
	if len(s.errs) == 0 {
		return nil
	}
	err := s.errs[0]
	s.errs = s.errs[1:]
	return err
}

func (s *statusSCM) calls() []scm.CommitStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]scm.CommitStatus(nil), s.got...)
}

// checkFixture is a succeeded run with a signed run attestation.
type checkFixture struct {
	fx
	run   db.Run
	clock time.Time
}

func newCheckFixture(t *testing.T) *checkFixture {
	t.Helper()
	f := setup(t)
	ctx := t.Context()
	sg, err := signerfile.Open(signerfile.Config{Path: filepath.Join(t.TempDir(), "server.key"), Create: true})
	require.NoError(t, err)
	att := attest.New(sg)
	require.NoError(t, f.st.InTx(ctx, func(q *db.Queries) error { return att.RegisterKey(ctx, q, time.Now()) }))
	f.eng, err = engine.New(f.st, engine.Options{Attester: att})
	require.NoError(t, err)

	v, err := f.svc.StartRun(ctx, "dan", "", "p", "pair", nil)
	require.NoError(t, err)
	id := v.State.Run.ID
	f.settle(t)
	for _, who := range []string{"lea", "lou"} {
		_, err = f.svc.Approve(ctx, who, id, "review", "")
		require.NoError(t, err)
	}
	f.settle(t)
	_, err = f.svc.SendSignal(ctx, "dan", "", id, "go", nil)
	require.NoError(t, err)
	f.settle(t)
	v, err = f.svc.GetRun(ctx, "dan", id)
	require.NoError(t, err)
	require.Equal(t, engine.RunSucceeded, v.State.Run.Status)
	return &checkFixture{fx: f, run: v.Row, clock: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
}

// mergeRequest records merge request n of the run, as scm.openMergeRequest
// does.
func (c *checkFixture) mergeRequest(t *testing.T, n int) db.MergeRequest {
	t.Helper()
	ctx := t.Context()
	q := c.st.Queries()
	nodes, err := q.ListNodes(ctx, c.run.ID)
	require.NoError(t, err)
	task, err := q.InsertTask(ctx, db.InsertTaskParams{ID: mustUUID(fmt.Sprintf("00000000-0000-0000-0000-%012d", n)), NodeID: nodes[0].ID,
		RunID: c.run.ID, Kind: "action", Jobspec: []byte("{}"), JobspecDigest: make([]byte, 32), Attempt: 1,
		IdempotencyKey: fmt.Sprintf("check-%d", n), CreatedAt: ts(c.clock), Pool: "default", ReqLabels: []string{}})
	require.NoError(t, err)
	mr, err := q.InsertMergeRequest(ctx, db.InsertMergeRequestParams{RunID: c.run.ID, NodeID: nodes[0].ID, TaskID: task.ID,
		Provider: "local", ExternalID: fmt.Sprint(n), Url: fmt.Sprintf("local://%d", n), SourceBranch: c.run.Branch,
		TargetBranch: "main", SourceSha: strings.Repeat(fmt.Sprint(n), 40), CreatedAt: ts(c.clock.Add(time.Duration(n) * time.Second))})
	require.NoError(t, err)
	return mr
}

func (c *checkFixture) checker(p scm.Provider, publicURL string) *MRChecker {
	k := NewMRChecker(c.st, func(name string) (scm.Provider, error) {
		if name != "local" {
			return nil, errors.New("unknown provider")
		}
		return p, nil
	}, publicURL, 0, slog.New(slog.DiscardHandler))
	k.now = func() time.Time { return c.clock }
	return k
}

// events lists the outbox events and audit actions about the run.
func (c *checkFixture) events(t *testing.T) (events []string, actions []string) {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, c.st.InTx(ctx, func(q *db.Queries) error {
		rows, err := q.ClaimOutbox(ctx, 1000)
		for _, r := range rows {
			if strings.HasPrefix(r.EventType, "dev.bloomery.mr.") {
				events = append(events, r.EventType+" "+string(r.Payload))
			}
		}
		return err
	}))
	logs, err := c.st.Queries().ListAudit(ctx, db.ListAuditParams{OrgID: c.run.OrgID, Limit: 1000})
	require.NoError(t, err)
	for _, l := range logs {
		if strings.HasPrefix(l.Action, "mr.") {
			actions = append(actions, l.Action)
		}
	}
	return events, actions
}

func (c *checkFixture) mr(t *testing.T, id pgtype.UUID) db.MergeRequest {
	t.Helper()
	all, err := c.st.Queries().ListMergeRequests(t.Context(), c.run.ID)
	require.NoError(t, err)
	for _, m := range all {
		if m.ID == id {
			return m
		}
	}
	t.Fatalf("no merge request %v", id)
	return db.MergeRequest{}
}

// ADR 0060: the status is set once the run attestation exists, links to
// the run's evidence and is recorded in audit and outbox.
func TestMRCheckerReportsEvidence(t *testing.T) {
	c := newCheckFixture(t)
	mr := c.mergeRequest(t, 1)
	p := &statusSCM{}
	k := c.checker(p, "https://bloomery.example.com/")
	did, err := k.Step(t.Context())
	require.NoError(t, err)
	require.True(t, did)
	runID := audit.UUIDString(c.run.ID)
	require.Len(t, p.calls(), 1)
	st := p.calls()[0]
	require.Equal(t, scm.CommitStatus{SHA: mr.SourceSha, Ref: c.run.Branch, Name: scm.EvidenceStatusName, State: scm.StatusSuccess,
		Title: "Evidence verified; run succeeded", Summary: st.Summary,
		DetailsURL: "https://bloomery.example.com/runs/" + runID + "?tab=evidence", ExternalID: runID}, st)
	require.Contains(t, st.Summary, "Bloomery evidence verified")
	require.Contains(t, st.Summary, "bloomery verify bundle.json")
	require.Equal(t, "./x", p.repo[0].URL, "the project's repository from the run snapshot")
	require.True(t, c.mr(t, mr.ID).CheckReportedAt.Valid)

	did, err = k.Step(t.Context())
	require.NoError(t, err)
	require.False(t, did, "set once")
	events, actions := c.events(t)
	require.Equal(t, []string{"mr.check"}, actions)
	require.Len(t, events, 1)
	require.Contains(t, events[0], EventMRCheckReported)
	require.Contains(t, events[0], `"state": "success"`)

	// Without a public URL there is no link; the status is still set.
	c.mergeRequest(t, 2)
	_, err = c.checker(p, "").Step(t.Context())
	require.NoError(t, err)
	require.Empty(t, p.calls()[1].DetailsURL)
}

// ADR 0060: a failed call waits with backoff and does not hold up the
// merge request behind it; an unknown commit, a provider without statuses
// and too many failures end the retries.
func TestMRCheckerRetriesAndGivesUp(t *testing.T) {
	c := newCheckFixture(t)
	first, second := c.mergeRequest(t, 1), c.mergeRequest(t, 2)
	boom := errors.New("scm github: HTTP 502: bad gateway")
	p := &statusSCM{errs: []error{boom}}
	k := c.checker(p, "")
	ctx := t.Context()

	did, err := k.Step(ctx)
	require.True(t, did)
	require.ErrorIs(t, err, boom)
	got := c.mr(t, first.ID)
	require.EqualValues(t, 1, got.CheckAttempts)
	require.Equal(t, c.clock.Add(CheckRetryDelay(1)), got.CheckRetryAt.Time.UTC())
	require.False(t, got.CheckReportedAt.Valid)

	did, err = k.Step(ctx)
	require.NoError(t, err)
	require.True(t, did)
	require.Equal(t, second.SourceSha, p.calls()[1].SHA, "the next merge request goes ahead")
	did, err = k.Step(ctx)
	require.NoError(t, err)
	require.False(t, did, "the failed one waits")

	c.clock = c.clock.Add(CheckRetryDelay(1))
	did, err = k.Step(ctx)
	require.NoError(t, err)
	require.True(t, did)
	require.True(t, c.mr(t, first.ID).CheckReportedAt.Valid)

	// A provider without commit statuses: done, nothing recorded.
	unsupported := c.mergeRequest(t, 3)
	p.errs = []error{fmt.Errorf("plugin: %w", scm.ErrNotSupported)}
	_, err = k.Step(ctx)
	require.NoError(t, err)
	require.True(t, c.mr(t, unsupported.ID).CheckReportedAt.Valid)
	_, actions := c.events(t)
	require.Equal(t, []string{"mr.check", "mr.check"}, actions)

	// An unknown commit: abandoned at once.
	gone := c.mergeRequest(t, 4)
	p.errs = []error{fmt.Errorf("commit: %w", scm.ErrNotFound)}
	_, err = k.Step(ctx)
	require.ErrorIs(t, err, scm.ErrNotFound)
	require.True(t, c.mr(t, gone.ID).CheckReportedAt.Valid)

	// Every attempt fails: abandoned after the last.
	failing := c.mergeRequest(t, 5)
	p.errs = nil
	for range maxCheckAttempts {
		p.errs = append(p.errs, boom)
	}
	for i := range maxCheckAttempts {
		did, err := k.Step(ctx)
		require.True(t, did, "attempt %d", i+1)
		require.ErrorIs(t, err, boom)
		if i < maxCheckAttempts-1 {
			require.False(t, c.mr(t, failing.ID).CheckReportedAt.Valid)
			c.clock = c.mr(t, failing.ID).CheckRetryAt.Time
		}
	}
	require.True(t, c.mr(t, failing.ID).CheckReportedAt.Valid)
	did, err = k.Step(ctx)
	require.NoError(t, err)
	require.False(t, did)

	events, actions := c.events(t)
	require.Equal(t, []string{"mr.check", "mr.check", "mr.check.abandoned", "mr.check.abandoned"}, actions)
	require.Len(t, events, 4)
	require.Contains(t, events[2], `"reason": "notFound"`)
	require.Contains(t, events[3], `"reason": "attempts"`)
	require.Contains(t, events[3], fmt.Sprintf(`"attempts": %d`, maxCheckAttempts))
}
