// Package metrics computes the process metrics of DESIGN §22.2 from the
// metric_runs and metric_node_groups views.
package metrics

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/authz"
	"github.com/duongbinh2k1/bloomery/internal/store"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
)

// ErrForbidden means the caller may not see the metrics asked for.
var ErrForbidden = errors.New("forbidden")

// Filter narrows the runs measured; empty fields match everything. Runs
// are selected by creation time in [Since, Until).
type Filter struct {
	Project, Workflow, Pack string
	Since, Until            time.Time
}

// Value is a metric with the number of samples it was computed from; a
// metric with no samples has OK false.
type Value struct {
	Value   float64
	Samples int64
	OK      bool
}

// Process are the DESIGN §22.2 metrics. Durations are in seconds, cost in
// USD.
type Process struct {
	Runs, SucceededRuns, AcceptedRuns int64
	FirstPassRate                     Value // agent node groups that succeeded at visit 1
	ReworkAvg                         Value // extra visits per looped node group
	ApprovalWait                      Value // median seconds from waiting_approval to a decision
	LeadTime                          Value // median seconds from creation to success
	CostPerAccepted                   Value // total cost / runs with a merged MR
	AutoRate                          Value // succeeded non-human nodes without feedback or a raised budget
	TotalCostUSD                      float64
}

// Service answers metrics queries.
type Service struct {
	store *store.Store
	authz authz.Authorizer
}

// New returns a Service.
func New(st *store.Store, az authz.Authorizer) *Service { return &Service{store: st, authz: az} }

// Process returns the process metrics for f. Project metrics need read
// access to the project; metrics across projects need org-admin.
func (s *Service) Process(ctx context.Context, actor string, f Filter) (Process, error) {
	if err := s.authorize(ctx, actor, f.Project); err != nil {
		return Process{}, err
	}
	since, until := f.Since, f.Until
	if until.IsZero() {
		until = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	if !since.Before(until) {
		return Process{}, fmt.Errorf("since must be before until: %w", ErrInvalid)
	}
	r, err := s.store.Queries().ProcessMetrics(ctx, db.ProcessMetricsParams{Project: f.Project, Workflow: f.Workflow, Pack: f.Pack,
		Since: pgtype.Timestamptz{Time: since, Valid: true}, Until: pgtype.Timestamptz{Time: until, Valid: true}})
	if err != nil {
		return Process{}, fmt.Errorf("process metrics: %w", err)
	}
	return fromRow(r), nil
}

// ErrInvalid means the filter is malformed.
var ErrInvalid = errors.New("invalid filter")

func (s *Service) authorize(ctx context.Context, actor, project string) error {
	action, target := authz.ActionRunnerAdmin, authz.Target{Kind: "Metrics", Scope: "org"}
	if project != "" {
		action, target = authz.ActionRunRead, authz.Target{Kind: "Run", Scope: "project/" + project}
	}
	d, err := s.authz.Authorize(ctx, authz.Subject{ID: actor}, action, target)
	if err != nil {
		return fmt.Errorf("authorize metrics: %w", err)
	}
	if !d.Allowed {
		if project == "" {
			return fmt.Errorf("metrics across projects need org-admin: %w", ErrForbidden)
		}
		return fmt.Errorf("%s: %w", d.Reason, ErrForbidden)
	}
	return nil
}

func ratio(num, den int64) Value {
	if den == 0 {
		return Value{}
	}
	return Value{Value: float64(num) / float64(den), Samples: den, OK: true}
}

func fromRow(r db.ProcessMetricsRow) Process {
	p := Process{Runs: r.Runs, SucceededRuns: r.SucceededRuns, AcceptedRuns: r.AcceptedRuns, TotalCostUSD: r.TotalCost,
		FirstPassRate: ratio(r.AgentFirstPass, r.AgentGroups),
		ReworkAvg:     ratio(r.LoopedExtra, r.LoopedGroups),
		AutoRate:      ratio(r.AutoCount, r.AutoTotal),
	}
	if r.DecidedHuman > 0 {
		p.ApprovalWait = Value{Value: r.ApprovalWaitMedian, Samples: r.DecidedHuman, OK: true}
	}
	if r.SucceededRuns > 0 {
		p.LeadTime = Value{Value: r.LeadTimeMedian, Samples: r.SucceededRuns, OK: true}
	}
	if r.AcceptedRuns > 0 {
		p.CostPerAccepted = Value{Value: r.TotalCost / float64(r.AcceptedRuns), Samples: r.AcceptedRuns, OK: true}
	}
	return p
}
