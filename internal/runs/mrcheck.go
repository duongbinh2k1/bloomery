package runs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/attest"
	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/outbox"
	"github.com/duongbinh2k1/bloomery/internal/store"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/evidence"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
)

// Events of the evidence status (ADR 0060).
const (
	// EventMRCheckReported: the merge request's commit shows its run's
	// evidence status.
	EventMRCheckReported = "dev.bloomery.mr.check_reported"
	// EventMRCheckAbandoned: the status could not be set and the server
	// stopped trying (unknown commit, or every attempt failed).
	EventMRCheckAbandoned = "dev.bloomery.mr.check_abandoned"
)

// Retries of a failed status (ADR 0060): the delay doubles from
// checkRetryBase up to checkRetryMax; after maxCheckAttempts failures,
// about three and a half hours, the server gives up.
const (
	checkRetryBase   = 10 * time.Second
	checkRetryMax    = time.Hour
	maxCheckAttempts = 12
)

// MRChecker sets the evidence status (ADR 0060) on the commit every merge
// request of a run was opened at, once the run attestation exists. Like
// MRCommenter it claims one merge request at a time with a row lock, so
// several replicas may run it; unlike it, a failure waits with backoff and
// does not hold up the merge requests behind it. Setting a status again
// replaces it, so a crash between the call and the commit is harmless.
type MRChecker struct {
	store     *store.Store
	scm       SCMResolver
	publicURL string
	log       *slog.Logger
	poll      time.Duration
	now       func() time.Time
}

// NewMRChecker returns a checker polling every poll (1s when zero).
// publicURL, when set, is where the status links to the run's evidence.
func NewMRChecker(st *store.Store, scmFor SCMResolver, publicURL string, poll time.Duration, log *slog.Logger) *MRChecker {
	if poll <= 0 {
		poll = time.Second
	}
	return &MRChecker{store: st, scm: scmFor, publicURL: strings.TrimRight(publicURL, "/"), log: log, poll: poll, now: time.Now}
}

// Run sets statuses until ctx ends.
func (c *MRChecker) Run(ctx context.Context) {
	for ctx.Err() == nil {
		did, callErr, err := c.step(ctx)
		for _, e := range []error{callErr, err} {
			if e != nil && ctx.Err() == nil {
				c.log.ErrorContext(ctx, "merge request evidence status", "error", e)
			}
		}
		// A failed call waits in the table; a failed transaction is
		// retried on the next poll.
		if !did || err != nil {
			select {
			case <-ctx.Done():
			case <-time.After(c.poll):
			}
		}
	}
}

// Step handles one merge request; it reports whether it found one. A
// failed call is recorded for a later retry and returned.
func (c *MRChecker) Step(ctx context.Context) (bool, error) {
	found, callErr, err := c.step(ctx)
	return found, errors.Join(callErr, err)
}

// step returns the SCM call's error apart from the transaction's.
func (c *MRChecker) step(ctx context.Context) (bool, error, error) {
	found := false
	var callErr error
	err := c.store.InTx(ctx, func(q *db.Queries) error {
		now := c.now()
		mr, err := q.ClaimMergeRequestForCheck(ctx, pgtype.Timestamptz{Time: now, Valid: true})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("claim merge request: %w", err)
		}
		found = true
		run, err := q.GetRun(ctx, mr.RunID)
		if err != nil {
			return fmt.Errorf("load run: %w", err)
		}
		b, err := attest.Bundle(ctx, q, run)
		if err != nil {
			return err
		}
		st := EvidenceStatus(evidence.Verify(b, evidence.Options{}), run.Status, mr, c.detailsURL(run))
		callErr = c.set(ctx, mr, run, st)
		switch {
		case callErr == nil:
			return c.reported(ctx, q, run, mr, st, now)
		case errors.Is(callErr, scm.ErrNotSupported):
			// Nothing to show on this SCM: done, nothing happened.
			callErr = nil
			return q.MarkMergeRequestCheckReported(ctx, db.MarkMergeRequestCheckReportedParams{Now: ts(now), ID: mr.ID})
		case errors.Is(callErr, scm.ErrNotFound):
			return c.abandon(ctx, q, run, mr, "notFound", now)
		case mr.CheckAttempts+1 >= maxCheckAttempts:
			return c.abandon(ctx, q, run, mr, "attempts", now)
		}
		retry := now.Add(CheckRetryDelay(int(mr.CheckAttempts) + 1))
		return q.DeferMergeRequestCheck(ctx, db.DeferMergeRequestCheckParams{RetryAt: ts(retry), ID: mr.ID})
	})
	if err != nil {
		return found, nil, err
	}
	return found, callErr, nil
}

// CheckRetryDelay is the wait after the attempt-th failure.
func CheckRetryDelay(attempt int) time.Duration {
	d := checkRetryBase
	for i := 1; i < attempt && d < checkRetryMax; i++ {
		d *= 2
	}
	return min(d, checkRetryMax)
}

// detailsURL links to the run's evidence tab, or is empty without a public
// URL or when the link would be too long for the SCM.
func (c *MRChecker) detailsURL(run db.Run) string {
	if c.publicURL == "" {
		return ""
	}
	u := c.publicURL + "/runs/" + audit.UUIDString(run.ID) + "?tab=evidence"
	if len(u) > scm.MaxStatusDetailsURL {
		c.log.Warn("publicURL is too long to link from a commit status", "run_id", audit.UUIDString(run.ID))
		return ""
	}
	return u
}

func (c *MRChecker) set(ctx context.Context, mr db.MergeRequest, run db.Run, st scm.CommitStatus) error {
	p, err := c.scm(mr.Provider)
	if err != nil {
		return fmt.Errorf("scm provider %s: %w", mr.Provider, err)
	}
	var repo struct {
		Repo scm.RepoRef `json:"repo"`
	}
	if err := json.Unmarshal(run.Snapshot, &repo); err != nil {
		return fmt.Errorf("run snapshot: %w", err)
	}
	cctx, cancel := context.WithTimeout(ctx, commentTimeout)
	defer cancel()
	if err := p.SetCommitStatus(cctx, scm.RepoRef{Provider: mr.Provider, URL: repo.Repo.URL}, st); err != nil {
		return fmt.Errorf("evidence status on merge request %s: %w", mr.ExternalID, err)
	}
	return nil
}

// EvidenceStatus is the status for a merge request of a run: success only
// when the evidence verifies and the run succeeded. Its summary is the
// verification comment: verdict, attestation counts and the offline
// command, never prompts or secrets.
func EvidenceStatus(rep evidence.Report, outcome string, mr db.MergeRequest, detailsURL string) scm.CommitStatus {
	verdict, state := "Evidence verified", scm.StatusSuccess
	if !rep.Valid {
		verdict, state = "Evidence did not verify", scm.StatusFailure
	}
	if outcome != string(engine.RunSucceeded) {
		state = scm.StatusFailure
	}
	return scm.CommitStatus{SHA: mr.SourceSha, Ref: mr.SourceBranch, Name: scm.EvidenceStatusName, State: state,
		Title: verdict + "; run " + outcome, Summary: truncateRunes(VerificationComment(rep, outcome), scm.MaxStatusSummary),
		DetailsURL: detailsURL, ExternalID: audit.UUIDString(mr.RunID)}
}

// truncateRunes keeps at most n characters of s, marking a cut with "…".
func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func (c *MRChecker) reported(ctx context.Context, q *db.Queries, run db.Run, mr db.MergeRequest, st scm.CommitStatus, now time.Time) error {
	if err := q.MarkMergeRequestCheckReported(ctx, db.MarkMergeRequestCheckReportedParams{Now: ts(now), ID: mr.ID}); err != nil {
		return fmt.Errorf("mark evidence status reported: %w", err)
	}
	return c.record(ctx, q, run, "mr.check", EventMRCheckReported, map[string]any{"runId": audit.UUIDString(run.ID),
		"mergeRequest": mr.Provider + "/" + mr.ExternalID, "url": mr.Url, "sha": mr.SourceSha, "state": st.State}, now)
}

// abandon stops retrying; reason is notFound (the SCM does not know the
// commit) or attempts (every attempt failed).
func (c *MRChecker) abandon(ctx context.Context, q *db.Queries, run db.Run, mr db.MergeRequest, reason string, now time.Time) error {
	if err := q.MarkMergeRequestCheckReported(ctx, db.MarkMergeRequestCheckReportedParams{Now: ts(now), ID: mr.ID}); err != nil {
		return fmt.Errorf("mark evidence status abandoned: %w", err)
	}
	return c.record(ctx, q, run, "mr.check.abandoned", EventMRCheckAbandoned, map[string]any{"runId": audit.UUIDString(run.ID),
		"mergeRequest": mr.Provider + "/" + mr.ExternalID, "url": mr.Url, "sha": mr.SourceSha, "reason": reason,
		"attempts": mr.CheckAttempts + 1}, now)
}

func (c *MRChecker) record(ctx context.Context, q *db.Queries, run db.Run, action, event string, data map[string]any, now time.Time) error {
	target := "run/" + audit.UUIDString(run.ID)
	raw, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("encode audit data: %w", err)
	}
	if _, err := audit.Append(ctx, q, audit.Entry{OrgID: run.OrgID, Time: now, Actor: "server", Action: action,
		Target: target, Data: raw}); err != nil {
		return err
	}
	return outbox.Enqueue(ctx, q, outbox.Event{Type: event, Subject: target, Data: data, Time: now})
}
