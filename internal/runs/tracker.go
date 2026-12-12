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

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/tracker"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// TrackerResolver returns the tracker provider configured under a name.
type TrackerResolver func(name string) (tracker.Provider, error)

// WithTrackers lets tracker webhooks start runs and keeps their tickets
// in step with the runs (ADR 0039). Issue triggers must be on too.
func WithTrackers(r TrackerResolver) Option {
	return func(s *Service) { s.trackers = r }
}

// Tracker audit action and event.
const (
	AuditActionTrackerComment = "tracker.comment"
	EventTrackerCommented     = "dev.bloomery.tracker.commented"
)

// Tracker sync tuning.
const (
	DefaultTrackerPoll   = 2 * time.Second
	trackerTimeout       = 15 * time.Second
	trackerMaxAttempts   = 10
	trackerBackoffBase   = 5 * time.Second
	trackerBackoffCeil   = 30 * time.Minute
	trackerErrorMaxBytes = 500
)

// DeliverTracker handles a verified tracker webhook for project, whose
// spec.tracker must name provider: it may link an identity or start runs,
// which the issue then follows (ADR 0039).
func (s *Service) DeliverTracker(ctx context.Context, provider, project string, ev tracker.Event) (InboundResult, error) {
	spec, err := s.projectSpec(ctx, project)
	if errors.Is(err, resource.ErrNotFound) || (err == nil && (spec.Tracker == nil || spec.Tracker.Provider != provider)) {
		return InboundResult{}, ErrUnknownHook
	}
	if err != nil {
		return InboundResult{}, err
	}
	if !strings.EqualFold(ev.Issue.Project, spec.Tracker.Project) {
		return InboundResult{}, reject("project/"+project, resource.ReasonInvalid, "issue",
			"%s belongs to tracker project %q, not %q", ev.Issue.Key, ev.Issue.Project, spec.Tracker.Project)
	}
	var res InboundResult
	err = s.deliverOnce(ctx, provider, project, ev.DeliveryID, func() error {
		src, iev := s.trackerIssue(provider, spec.Tracker, ev)
		ids, err := s.onIssue(ctx, src, project, ev.DeliveryID, iev)
		res.Runs = ids
		return err
	})
	return res, err
}

// trackerIssue adapts a tracker event: replies are comments on the
// ticket, and the runs it starts are recorded for sync with the project's
// transitions as they are now (ADR 0064).
func (s *Service) trackerIssue(provider string, pt *api.ProjectTracker, ev tracker.Event) (issueSource, issueEvent) {
	ref := tracker.IssueRef{Key: ev.Issue.Key}
	src := issueSource{provider: provider, source: api.RunSourceTracker,
		mention: func(id string) string { return "`" + id + "`" },
		reply: func(ctx context.Context, body string) {
			p, err := s.trackerProvider(provider)
			if err == nil {
				err = p.Comment(ctx, ref, body)
			}
			if err != nil {
				s.logger().WarnContext(ctx, "reply on ticket", "provider", provider, "issue", ref.Key, "error", err)
			}
		},
		tracked: func(ctx context.Context, q *db.Queries, runID pgtype.UUID) error {
			transitions, err := transitionsJSON(pt)
			if err != nil {
				return err
			}
			now := ts(s.now())
			if err := q.InsertTrackerIssue(ctx, db.InsertTrackerIssueParams{RunID: runID, Provider: provider,
				IssueKey: ref.Key, Transitions: transitions, Now: now}); err != nil {
				return fmt.Errorf("record tracker issue: %w", err)
			}
			return nil
		}}
	return src, issueEvent{kind: ev.Kind, sender: ev.Sender, senderIsBot: ev.SenderIsBot, addedLabels: ev.AddedLabels, comment: ev.Comment,
		issue: issueFields{number: ev.Issue.Key, title: ev.Issue.Title, body: ev.Issue.Body, url: ev.Issue.URL,
			author: ev.Issue.Author, labels: ev.Issue.Labels}}
}

func (s *Service) trackerProvider(name string) (tracker.Provider, error) {
	if s.trackers == nil {
		return nil, errors.New("no issue trackers are configured on this server")
	}
	return s.trackers(name)
}

// TrackerSync keeps the tickets runs were started from in step with
// them: a link to the run and to each merge request, and one comment
// when the run ends. Every server runs one; rows are claimed with SKIP
// LOCKED.
type TrackerSync struct {
	svc  *Service
	poll time.Duration
	log  *slog.Logger
	now  func() time.Time
}

// NewTrackerSync returns a sync loop for svc, which must have WithTrackers.
func NewTrackerSync(svc *Service, poll time.Duration, log *slog.Logger) *TrackerSync {
	if poll <= 0 {
		poll = DefaultTrackerPoll
	}
	return &TrackerSync{svc: svc, poll: poll, log: log, now: svc.now}
}

// Run works until ctx ends.
func (t *TrackerSync) Run(ctx context.Context) {
	for ctx.Err() == nil {
		found, err := t.Step(ctx)
		if err != nil && ctx.Err() == nil {
			t.log.Warn("tracker sync", "err", err)
		}
		if found && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
		case <-time.After(t.poll):
		}
	}
}

// Step brings one ticket up to date with its run; it reports whether it
// found one. A failed call is retried with backoff.
func (t *TrackerSync) Step(ctx context.Context) (bool, error) {
	now := t.now().UTC()
	found := false
	err := t.svc.store.InTx(ctx, func(q *db.Queries) error {
		ti, err := q.ClaimTrackerIssue(ctx, ts(now))
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("claim tracker issue: %w", err)
		}
		found = true
		run, err := q.GetRun(ctx, ti.RunID)
		if err != nil {
			return fmt.Errorf("load run: %w", err)
		}
		mrs, err := q.ListMergeRequests(ctx, ti.RunID)
		if err != nil {
			return fmt.Errorf("list merge requests: %w", err)
		}
		var tr api.TrackerTransitions
		if err := json.Unmarshal(ti.Transitions, &tr); err != nil {
			return fmt.Errorf("tracker transitions of run %s: %w", audit.UUIDString(ti.RunID), err)
		}
		status := engine.RunStatus(run.Status)
		ended := status.Terminal()
		stage, target := nextTransition(tr, ti.ShownStage, status, len(mrs))
		moved, err := t.show(ctx, ti, run, mrs, ended, stage, target)
		if err != nil {
			return t.fail(ctx, q, ti, err, now)
		}
		if err := q.MarkTrackerIssue(ctx, db.MarkTrackerIssueParams{RunID: ti.RunID, ShownStatus: run.Status,
			ShownMrs: int32(len(mrs)), ShownStage: stage, Closed: ended, Now: ts(now)}); err != nil { //nolint:gosec // a run has few merge requests
			return fmt.Errorf("mark tracker issue: %w", err)
		}
		if moved != nil {
			if moved.skipped != nil {
				t.log.Warn("ticket not moved", "run_id", audit.UUIDString(ti.RunID), "provider", ti.Provider, "issue", ti.IssueKey,
					"status", moved.status, "err", moved.skipped)
			}
			if err := recordTransition(ctx, q, run, ti, moved, now); err != nil {
				return err
			}
		}
		if !ended {
			return nil
		}
		return record(ctx, q, run, "server", AuditActionTrackerComment, EventTrackerCommented, map[string]any{
			"runId": audit.UUIDString(run.ID), "provider": ti.Provider, "issue": ti.IssueKey, "status": run.Status}, now)
	})
	return found, err
}

// show updates the ticket: the links, the transition to target (ADR
// 0064) and the final comment once ended, in that order, so a ticket is
// commented on only after it moved.
func (t *TrackerSync) show(ctx context.Context, ti db.TrackerIssue, run db.Run, mrs []db.MergeRequest, ended bool,
	stage, target string) (*transitionResult, error) {
	p, err := t.svc.trackerProvider(ti.Provider)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, trackerTimeout)
	defer cancel()
	ref := tracker.IssueRef{Key: ti.IssueKey}
	id := audit.UUIDString(run.ID)
	if u := t.svc.runURL(id); u != "" {
		if err := p.Link(ctx, ref, tracker.Link{ID: "bloomery:run:" + id, URL: u, Title: fmt.Sprintf("Bloomery: %s (%s)", run.Workflow, run.Status),
			Summary: "Run " + id + ", started by " + run.TriggeredBy, Resolved: ended}); err != nil {
			return nil, err
		}
	}
	for _, mr := range mrs {
		if err := p.Link(ctx, ref, tracker.Link{ID: "bloomery:mr:" + audit.UUIDString(mr.ID), URL: mr.Url,
			Title:   fmt.Sprintf("Merge request %s: %s → %s", mr.ExternalID, mr.SourceBranch, mr.TargetBranch),
			Summary: "Opened by Bloomery run " + id}); err != nil {
			return nil, err
		}
	}
	moved, err := transition(ctx, p, ref, stage, target)
	if err != nil || !ended {
		return moved, err
	}
	return moved, p.Comment(ctx, ref, t.svc.finalComment(run, mrs))
}

// finalComment reports how a run ended, with its merge requests and where
// its evidence is.
func (s *Service) finalComment(run db.Run, mrs []db.MergeRequest) string {
	id := audit.UUIDString(run.ID)
	var sb strings.Builder
	fmt.Fprintf(&sb, "Bloomery run `%s` of `%s` ended: **%s**.\n", id, run.Workflow, run.Status)
	for _, mr := range mrs {
		fmt.Fprintf(&sb, "\n- Merge request: [%s](%s)", mr.ExternalID, mr.Url)
	}
	if len(mrs) > 0 {
		sb.WriteString("\n")
	}
	if u := s.runURL(id); u != "" {
		fmt.Fprintf(&sb, "\nRun and evidence: [run %s](%s)\n", id, u)
	}
	fmt.Fprintf(&sb, "\nVerify the evidence: `bloomery evidence export %s > bundle.json && bloomery evidence verify bundle.json`\n", id)
	return sb.String()
}

// trackerErrorText is an error as recorded: at most trackerErrorMaxBytes.
func trackerErrorText(err error) string {
	msg := err.Error()
	if len(msg) > trackerErrorMaxBytes {
		msg = msg[:trackerErrorMaxBytes]
	}
	return msg
}

// fail records a failed sync; a missing issue, or too many attempts,
// closes the row.
func (t *TrackerSync) fail(ctx context.Context, q *db.Queries, ti db.TrackerIssue, cause error, now time.Time) error {
	attempts := int(ti.Attempts) + 1
	closed := errors.Is(cause, tracker.ErrNotFound) || attempts >= trackerMaxAttempts
	backoff := min(trackerBackoffBase<<min(attempts, 20), trackerBackoffCeil)
	msg := trackerErrorText(cause)
	t.log.Warn("ticket not updated", "run_id", audit.UUIDString(ti.RunID), "provider", ti.Provider, "issue", ti.IssueKey,
		"attempt", attempts, "gave_up", closed, "err", cause)
	if err := q.FailTrackerIssue(ctx, db.FailTrackerIssueParams{RunID: ti.RunID, LastError: msg, Closed: closed,
		NextAttemptAt: ts(now.Add(backoff)), Now: ts(now)}); err != nil {
		return fmt.Errorf("record tracker failure: %w", err)
	}
	return nil
}
