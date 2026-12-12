package runs

import (
	"context"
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
		src, iev := s.trackerIssue(provider, ev)
		ids, err := s.onIssue(ctx, src, project, ev.DeliveryID, iev)
		res.Runs = ids
		return err
	})
	return res, err
}

// trackerIssue adapts a tracker event: replies are comments on the
// ticket, and the runs it starts are recorded for sync.
func (s *Service) trackerIssue(provider string, ev tracker.Event) (issueSource, issueEvent) {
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
			now := ts(s.now())
			if err := q.InsertTrackerIssue(ctx, db.InsertTrackerIssueParams{RunID: runID, Provider: provider,
				IssueKey: ref.Key, Now: now}); err != nil {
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
		ended := engine.RunStatus(run.Status).Terminal()
		if err := t.show(ctx, ti, run, mrs, ended); err != nil {
			return t.fail(ctx, q, ti, err, now)
		}
		if err := q.MarkTrackerIssue(ctx, db.MarkTrackerIssueParams{RunID: ti.RunID, ShownStatus: run.Status,
			ShownMrs: int32(len(mrs)), Closed: ended, Now: ts(now)}); err != nil { //nolint:gosec // a run has few merge requests
			return fmt.Errorf("mark tracker issue: %w", err)
		}
		if !ended {
			return nil
		}
		return record(ctx, q, run, "server", AuditActionTrackerComment, EventTrackerCommented, map[string]any{
			"runId": audit.UUIDString(run.ID), "provider": ti.Provider, "issue": ti.IssueKey, "status": run.Status}, now)
	})
	return found, err
}

// show updates the ticket: the links, and the final comment once ended.
func (t *TrackerSync) show(ctx context.Context, ti db.TrackerIssue, run db.Run, mrs []db.MergeRequest, ended bool) error {
	p, err := t.svc.trackerProvider(ti.Provider)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, trackerTimeout)
	defer cancel()
	ref := tracker.IssueRef{Key: ti.IssueKey}
	id := audit.UUIDString(run.ID)
	if u := t.svc.runURL(id); u != "" {
		if err := p.Link(ctx, ref, tracker.Link{ID: "bloomery:run:" + id, URL: u, Title: fmt.Sprintf("Bloomery: %s (%s)", run.Workflow, run.Status),
			Summary: "Run " + id + ", started by " + run.TriggeredBy, Resolved: ended}); err != nil {
			return err
		}
	}
	for _, mr := range mrs {
		if err := p.Link(ctx, ref, tracker.Link{ID: "bloomery:mr:" + audit.UUIDString(mr.ID), URL: mr.Url,
			Title:   fmt.Sprintf("Merge request %s: %s → %s", mr.ExternalID, mr.SourceBranch, mr.TargetBranch),
			Summary: "Opened by Bloomery run " + id}); err != nil {
			return err
		}
	}
	if !ended {
		return nil
	}
	return p.Comment(ctx, ref, t.svc.finalComment(run, mrs))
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

// fail records a failed sync; a missing issue, or too many attempts,
// closes the row.
func (t *TrackerSync) fail(ctx context.Context, q *db.Queries, ti db.TrackerIssue, cause error, now time.Time) error {
	attempts := int(ti.Attempts) + 1
	closed := errors.Is(cause, tracker.ErrNotFound) || attempts >= trackerMaxAttempts
	backoff := min(trackerBackoffBase<<min(attempts, 20), trackerBackoffCeil)
	msg := cause.Error()
	if len(msg) > trackerErrorMaxBytes {
		msg = msg[:trackerErrorMaxBytes]
	}
	t.log.Warn("ticket not updated", "run_id", audit.UUIDString(ti.RunID), "provider", ti.Provider, "issue", ti.IssueKey,
		"attempt", attempts, "gave_up", closed, "err", cause)
	if err := q.FailTrackerIssue(ctx, db.FailTrackerIssueParams{RunID: ti.RunID, LastError: msg, Closed: closed,
		NextAttemptAt: ts(now.Add(backoff)), Now: ts(now)}); err != nil {
		return fmt.Errorf("record tracker failure: %w", err)
	}
	return nil
}
