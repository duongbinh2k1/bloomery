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
	"github.com/duongbinh2k1/bloomery/internal/outbox"
	"github.com/duongbinh2k1/bloomery/internal/store"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/evidence"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
)

// EventMRVerificationCommented reports that a merge request received its
// run's verification result (DESIGN §18.2).
const EventMRVerificationCommented = "dev.bloomery.mr.verification_commented"

// commentTimeout bounds one SCM comment call.
const commentTimeout = 30 * time.Second

// MRCommenter comments the verification result on every merge request of a
// run once the run attestation exists. Several replicas may run it: each
// merge request is claimed with a row lock. Delivery is at least once: a
// crash between the comment and the commit repeats the comment.
type MRCommenter struct {
	store *store.Store
	scm   SCMResolver
	log   *slog.Logger
	poll  time.Duration
	now   func() time.Time
}

// NewMRCommenter returns a commenter polling every poll (1s when zero).
func NewMRCommenter(st *store.Store, scmFor SCMResolver, poll time.Duration, log *slog.Logger) *MRCommenter {
	if poll <= 0 {
		poll = time.Second
	}
	return &MRCommenter{store: st, scm: scmFor, log: log, poll: poll, now: time.Now}
}

// Run comments until ctx ends.
func (c *MRCommenter) Run(ctx context.Context) {
	for ctx.Err() == nil {
		did, err := c.Step(ctx)
		if err != nil && ctx.Err() == nil {
			c.log.ErrorContext(ctx, "merge request comment", "error", err)
		}
		if !did || err != nil {
			select {
			case <-ctx.Done():
			case <-time.After(c.poll):
			}
		}
	}
}

// Step comments on one merge request; it reports whether it found one. A
// failed comment leaves the merge request for the next poll.
func (c *MRCommenter) Step(ctx context.Context) (bool, error) {
	found := false
	err := c.store.InTx(ctx, func(q *db.Queries) error {
		mr, err := q.ClaimUncommentedMergeRequest(ctx)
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
		rep := evidence.Verify(b, evidence.Options{})
		if err := c.comment(ctx, mr, run, rep); err != nil {
			return err
		}
		now := c.now()
		if err := q.MarkMergeRequestCommented(ctx, db.MarkMergeRequestCommentedParams{Now: pgtype.Timestamptz{Time: now, Valid: true}, ID: mr.ID}); err != nil {
			return fmt.Errorf("mark merge request commented: %w", err)
		}
		return c.record(ctx, q, run, mr, rep, now)
	})
	return found, err
}

func (c *MRCommenter) comment(ctx context.Context, mr db.MergeRequest, run db.Run, rep evidence.Report) error {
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
	ref := scm.MRRef{Repo: scm.RepoRef{Provider: mr.Provider, URL: repo.Repo.URL}, ID: mr.ExternalID}
	if err := p.CommentMergeRequest(cctx, ref, VerificationComment(rep, run.Status)); err != nil {
		return fmt.Errorf("comment on merge request %s: %w", mr.ExternalID, err)
	}
	return nil
}

func (c *MRCommenter) record(ctx context.Context, q *db.Queries, run db.Run, mr db.MergeRequest, rep evidence.Report, now time.Time) error {
	target := "run/" + audit.UUIDString(run.ID)
	data := map[string]any{"runId": audit.UUIDString(run.ID), "mergeRequest": mr.Provider + "/" + mr.ExternalID,
		"url": mr.Url, "valid": rep.Valid}
	raw, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("encode audit data: %w", err)
	}
	if _, err := audit.Append(ctx, q, audit.Entry{OrgID: run.OrgID, Time: now, Actor: "server", Action: "mr.comment",
		Target: target, Data: raw}); err != nil {
		return err
	}
	return outbox.Enqueue(ctx, q, outbox.Event{Type: EventMRVerificationCommented, Subject: target, Data: data, Time: now})
}

// VerificationComment is the merge request comment for a verification
// report: the verdict, the attestation counts and how to check offline.
func VerificationComment(rep evidence.Report, outcome string) string {
	counts := map[string]int{}
	for _, e := range rep.Entries {
		counts[e.Kind]++
	}
	var sb strings.Builder
	if rep.Valid {
		sb.WriteString("✅ **Bloomery evidence verified**")
	} else {
		sb.WriteString("❌ **Bloomery evidence did not verify**")
	}
	fmt.Fprintf(&sb, " for run `%s` (outcome: %s).\n\n", rep.RunID, outcome)
	fmt.Fprintf(&sb, "%d attestations: %d task, %d node, %d run.\n", len(rep.Entries),
		counts[evidence.KindTask], counts[evidence.KindNode], counts[evidence.KindRun])
	for _, e := range rep.Errors {
		fmt.Fprintf(&sb, "- %s\n", e)
	}
	for _, e := range rep.Invalid() {
		fmt.Fprintf(&sb, "- %s: %s\n", e.Where(), strings.Join(e.Errors, "; "))
	}
	fmt.Fprintf(&sb, "\nCheck it yourself: `bloomery evidence export %s > bundle.json && bloomery evidence verify bundle.json`\n", rep.RunID)
	return sb.String()
}
