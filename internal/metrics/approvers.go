package metrics

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/authz"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
)

// QuickSuccession is the gap under which an approval follows the same
// person's previous decision "in quick succession" (ADR 0059): less than
// anyone needs to open a second request and read what it is about.
const QuickSuccession = 60 * time.Second

// Approver is how one person decided approvals in the period (ADR 0059).
// The figures are for calibrating approval steps (a step everyone approves
// in seconds without a word may not need a person), not for rating people.
type Approver struct {
	User                                    string
	Decisions, Approvals, Rejections        int64
	ApprovalsWithoutComment, QuickApprovals int64
	DecideSeconds                           Value // median seconds from the visit waiting to the decision
	RejectRate, NoCommentRate, QuickRate    Value // per decision, per approval, per approval
}

// Approvers returns the per-approver metrics of the top-level runs
// matching f and their subflows, ordered by user. Only org-admins may read
// them, with or without a project filter.
func (s *Service) Approvers(ctx context.Context, actor string, f Filter) ([]Approver, error) {
	d, err := s.authz.Authorize(ctx, authz.Subject{ID: actor}, authz.ActionApproverMetrics, authz.Target{Kind: "Metrics", Scope: "org"})
	if err != nil {
		return nil, fmt.Errorf("authorize approver metrics: %w", err)
	}
	if !d.Allowed {
		return nil, fmt.Errorf("%s: %w", d.Reason, ErrForbidden)
	}
	since, until, err := period(f)
	if err != nil {
		return nil, err
	}
	rows, err := s.store.Queries().ApproverMetrics(ctx, db.ApproverMetricsParams{Project: f.Project, Workflow: f.Workflow, Pack: f.Pack,
		Since: pgtype.Timestamptz{Time: since, Valid: true}, Until: pgtype.Timestamptz{Time: until, Valid: true},
		QuickSeconds: QuickSuccession.Seconds()})
	if err != nil {
		return nil, fmt.Errorf("approver metrics: %w", err)
	}
	out := make([]Approver, 0, len(rows))
	for _, r := range rows {
		a := Approver{User: r.UserID, Decisions: r.Decisions, Approvals: r.Approvals, Rejections: r.Rejections,
			ApprovalsWithoutComment: r.ApprovalsWithoutComment, QuickApprovals: r.QuickApprovals,
			RejectRate:    ratio(r.Rejections, r.Decisions),
			NoCommentRate: ratio(r.ApprovalsWithoutComment, r.Approvals),
			QuickRate:     ratio(r.QuickApprovals, r.Approvals),
		}
		if r.Timed > 0 {
			a.DecideSeconds = Value{Value: r.DecideMedian, Samples: r.Timed, OK: true}
		}
		out = append(out, a)
	}
	return out, nil
}
