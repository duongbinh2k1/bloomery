package engine

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"pgregory.net/rapid"

	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// sim is an in-memory Applier used to check Reconcile's invariants under a
// random environment (approvals, signals, task results, time, cancel).
type sim struct {
	st   RunState
	now  time.Time
	seq  int
	wake *time.Time
	keys map[string]bool // idempotency keys of enqueued tasks
}

func (s *sim) id(prefix string) string { s.seq++; return fmt.Sprintf("%s%d", prefix, s.seq) }

func (s *sim) node(id string) *Node {
	for i := range s.st.Nodes {
		if s.st.Nodes[i].ID == id {
			return &s.st.Nodes[i]
		}
	}
	return nil
}

// apply mirrors the real Applier: optimistic versions, unique activations,
// idempotent tasks. It fails the test on any conflict, because a single
// writer must never produce one.
func (s *sim) apply(t *rapid.T, d Decision) {
	if rt := d.RunTransition; rt != nil {
		if rt.Version != s.st.Run.Version {
			t.Fatalf("stale run version %d, have %d", rt.Version, s.st.Run.Version)
		}
		if s.st.Run.Status.Terminal() {
			t.Fatalf("run left terminal state %s", s.st.Run.Status)
		}
	}
	seen := map[string]bool{}
	for _, tr := range d.Transitions {
		if seen[tr.NodeID] {
			t.Fatalf("two transitions for node %s", tr.NodeID)
		}
		seen[tr.NodeID] = true
		n := s.node(tr.NodeID)
		if n == nil {
			t.Fatalf("transition for unknown node %s", tr.NodeID)
		}
		if n.Version != tr.Version {
			t.Fatalf("stale node version for %s", n.Key)
		}
		if !n.Status.Active() {
			t.Fatalf("node %s/%d left terminal state %s", n.Key, n.Visit, n.Status)
		}
		n.Status, n.Version = tr.To, n.Version+1
		if tr.Outputs != nil {
			n.Outputs = tr.Outputs
		}
		n.Error = tr.Error
		if tr.Start && n.StartedAt == nil {
			now := s.now
			n.StartedAt = &now
		}
	}
	for _, c := range d.CreateNodes {
		for _, n := range s.st.Nodes {
			if n.Key == c.Key && n.Visit == c.Visit && reflect.DeepEqual(n.ItemIndex, c.ItemIndex) {
				t.Fatalf("duplicate activation %s/%d", c.Key, c.Visit)
			}
		}
		status := NodeReady
		if c.Pending {
			status = NodePending
		}
		s.st.Nodes = append(s.st.Nodes, Node{ID: s.id("n"), Key: c.Key, Visit: c.Visit, Type: c.Type,
			Status: status, Feedback: c.Feedback, TriggeredBy: c.TriggeredBy, ReadyAt: s.now, Version: 1,
			ItemIndex: c.ItemIndex, ParentID: c.ParentID})
	}
	s.checkParallel(t)
	for _, task := range d.EnqueueTasks {
		for _, x := range s.st.Tasks {
			if x.NodeID == task.NodeID && x.Attempt == task.Attempt {
				t.Fatalf("duplicate task for node %s attempt %d", task.NodeID, task.Attempt)
			}
		}
		// The idempotency key is unique in the tasks table: a reused one
		// would silently enqueue nothing (ADR 0073).
		if s.keys == nil {
			s.keys = map[string]bool{}
		}
		if s.keys[task.IdempotencyKey] {
			t.Fatalf("idempotency key %s reused", task.IdempotencyKey)
		}
		s.keys[task.IdempotencyKey] = true
		if n := s.node(task.NodeID); n == nil || n.Status != NodeRunning {
			t.Fatalf("task enqueued for a node that is not running")
		}
		s.st.Tasks = append(s.st.Tasks, Task{ID: s.id("t"), NodeID: task.NodeID, Kind: task.Kind, Status: TaskQueued, Attempt: task.Attempt})
	}
	for _, id := range d.CancelTasks {
		for i := range s.st.Tasks {
			if s.st.Tasks[i].ID == id && s.st.Tasks[i].Status.Active() {
				s.st.Tasks[i].Status = TaskCanceled
			}
		}
	}
	for _, c := range d.ConsumeSignals {
		for i := range s.st.Signals {
			if s.st.Signals[i].ID == c.SignalID {
				if s.st.Signals[i].Consumed {
					t.Fatalf("signal %s consumed twice", c.SignalID)
				}
				s.st.Signals[i].Consumed = true
			}
		}
	}
	if rt := d.RunTransition; rt != nil {
		s.st.Run.Status, s.st.Run.Version = rt.To, s.st.Run.Version+1
	}
	s.wake = d.WakeAt
}

// checkParallel fails when a foreach has more children working than its
// maxParallel (2 in the test workflow).
func (s *sim) checkParallel(t *rapid.T) {
	working := map[string]int{}
	for _, n := range s.st.Nodes {
		if n.Child() && n.Status.Active() && n.Status != NodePending {
			working[n.ParentID]++
		}
	}
	for parent, n := range working {
		if n > 2 {
			t.Fatalf("foreach %s has %d children working; maxParallel is 2", parent, n)
		}
	}
}

// act lets the environment do one random thing; force makes it pick
// something that unblocks the run.
func (s *sim) act(t *rapid.T, force bool) {
	if !force && rapid.Bool().Draw(t, "idle") {
		s.now = s.now.Add(time.Duration(rapid.IntRange(0, 5).Draw(t, "minutes")) * time.Minute)
		return
	}
	if rapid.IntRange(0, 40).Draw(t, "cancelRoll") == 0 {
		s.st.Run.CancelRequested = true
		return
	}
	var options []func()
	for _, n := range s.st.Nodes {
		switch n.Status {
		case NodeWaitingApproval:
			options = append(options, func() {
				user := rapid.SampledFrom([]string{"bob", "carol", "dave"}).Draw(t, "user")
				for _, a := range s.st.Approvals {
					if a.NodeID == n.ID && a.UserID == user {
						return // one decision per person; the unique key rejects a second
					}
				}
				dec := rapid.SampledFrom([]string{DecisionApprove, DecisionReject}).Draw(t, "decision")
				s.st.Approvals = append(s.st.Approvals, Approval{NodeID: n.ID, UserID: user, Decision: dec,
					Comment: rapid.SampledFrom([]string{"", "add tests"}).Draw(t, "comment"), CreatedAt: s.now})
			})
		case NodeWaitingSignal:
			options = append(options, func() {
				switch rapid.IntRange(0, 2).Draw(t, "signalKind") {
				case 0:
					s.st.Signals = append(s.st.Signals, Signal{ID: s.id("s"), Name: "deployed",
						Payload: map[string]any{"env": rapid.SampledFrom([]string{"prod", "dev"}).Draw(t, "env")}, CreatedAt: s.now})
				case 1:
					s.st.Signals = append(s.st.Signals, Signal{ID: s.id("s"), Name: "unrelated", CreatedAt: s.now})
				default:
					if s.wake != nil {
						s.now = *s.wake
					}
				}
			})
		}
	}
	for _, n := range s.st.Nodes {
		if n.Status == NodeBlocked && n.Error != nil && n.Error.Code == ErrCodeBudget {
			// The owner raises the node's ceiling: SetNodeBudget makes it ready.
			options = append(options, func() {
				p := s.node(n.ID)
				spent := 0.0
				for _, x := range s.st.Nodes {
					if x.Key == p.Key {
						spent += x.CostUSD
					}
				}
				p.BudgetUSD = ptr(spent + 1)
				p.Status, p.Error, p.Version = NodeReady, nil, p.Version+1
			})
		}
	}
	for i := range s.st.Tasks {
		if s.st.Tasks[i].Status == TaskQueued {
			options = append(options, func() {
				task := &s.st.Tasks[i]
				task.Status = rapid.SampledFrom([]TaskStatus{TaskSucceeded, TaskSucceeded, TaskSucceeded, TaskFailed, TaskCanceled}).Draw(t, "taskResult")
				if task.Kind == TaskKindAgent {
					// An agent task is charged; a failed one may be the
					// gateway refusing a spent key (ADR 0073).
					cost := rapid.SampledFrom([]float64{0, 0.25, 0.75}).Draw(t, "cost")
					s.node(task.NodeID).CostUSD += cost
					s.st.Run.CostUSD += cost
					if task.Status == TaskFailed && rapid.Bool().Draw(t, "refused") {
						task.Error = &Error{Code: ErrCodeBudget, Message: "refused"}
					}
				}
			})
		}
	}
	if len(options) == 0 {
		s.now = s.now.Add(time.Minute)
		return
	}
	options[rapid.IntRange(0, len(options)-1).Draw(t, "option")]()
}

// TestReconcileProperties drives random runs to completion and checks that
// every Decision is consistent, deterministic and that runs always finish.
func TestReconcileProperties(t *testing.T) {
	r, err := NewReconciler()
	if err != nil {
		t.Fatal(err)
	}
	rapid.Check(t, func(t *rapid.T) {
		snap := testSnapshot()
		// design → fan (foreach over 0–4 stories, maxParallel 2) → review → …
		withNode("design", api.Node{Type: api.NodeAgent, Agent: "default", Prompt: "x ${{ feedback }}", Next: "fan"})(&snap)
		fan := snap.Spec.Nodes["fan"]
		fan.Next = "review"
		withNode("fan", fan)(&snap)
		if rapid.Bool().Draw(t, "budgeted") {
			withPolicy(map[string]any{"budget": map[string]any{"nodeUsdMax": 1.0}})(&snap)
		}
		s := &sim{now: t0, st: RunState{Run: Run{ID: "r1", Status: RunPending, TriggeredBy: "alice", Branch: "run/r1", Version: 1,
			Inputs: map[string]any{"title": "x", "size": int64(rapid.IntRange(1, 6).Draw(t, "size")),
				"stories": stories(rapid.IntRange(0, 4).Draw(t, "stories"))}}}}
		const maxSteps = 400
		for step := 0; step < maxSteps; step++ {
			d, err := r.Reconcile(snap, s.st, s.now)
			if err != nil {
				t.Fatalf("step %d: %v", step, err)
			}
			again, _ := r.Reconcile(snap, s.st, s.now)
			if !reflect.DeepEqual(d, again) {
				t.Fatalf("step %d: Reconcile is not deterministic", step)
			}
			if d.RunTransition != nil && d.RunTransition.To.Terminal() && (len(d.CreateNodes) > 0 || len(d.EnqueueTasks) > 0 || d.WakeAt != nil) {
				t.Fatalf("step %d: finished run still starts work: %+v", step, d)
			}
			if s.st.Run.Status.Terminal() {
				if !d.Empty() {
					t.Fatalf("terminal run produced a decision: %+v", d)
				}
				for _, n := range s.st.Nodes {
					if n.Status.Active() {
						t.Fatalf("terminal run has active node %s/%d (%s)", n.Key, n.Visit, n.Status)
					}
				}
				for _, task := range s.st.Tasks {
					if task.Status.Active() {
						t.Fatalf("terminal run has active task %s", task.ID)
					}
				}
				return
			}
			s.apply(t, d)
			s.act(t, d.Empty())
		}
		t.Fatalf("run did not finish in %d steps; status %s", maxSteps, s.st.Run.Status)
	})
}

// activeStatuses are the states each node type can hold while active.
var activeStatuses = map[string][]NodeStatus{
	"gate": {NodeReady}, "human": {NodeReady, NodeWaitingApproval}, "wait": {NodeReady, NodeWaitingSignal},
	"agent": {NodeReady, NodeRunning}, "script": {NodeReady, NodeRunning}, "action": {NodeReady, NodeRunning},
}

// genState draws an arbitrary well-formed running state, including several
// active nodes at once (which foreach will produce from M4 on).
func genState(t *rapid.T, snap Snapshot) RunState {
	keys := []string{"design", "review", "deployed", "check", "build", "notify", "pair", "strict", "open"}
	st := RunState{Run: Run{ID: "r1", Status: RunRunning, TriggeredBy: "alice", Version: 7,
		CancelRequested: rapid.IntRange(0, 9).Draw(t, "cancel") == 0,
		Inputs:          map[string]any{"title": "x", "size": int64(rapid.IntRange(1, 6).Draw(t, "size"))}}}
	visits := map[string]int{}
	for i := range rapid.IntRange(1, 5).Draw(t, "nodes") {
		key := rapid.SampledFrom(keys).Draw(t, "key")
		typ := snap.Spec.Nodes[key].Type
		visits[key]++
		status := rapid.SampledFrom(append([]NodeStatus{NodeSucceeded, NodeRejected, NodeFailed}, activeStatuses[typ]...)).Draw(t, "status")
		n := nd(fmt.Sprintf("n%d", i), key, visits[key], typ, status)
		st.Nodes = append(st.Nodes, n)
		if status == NodeRunning {
			st.Tasks = append(st.Tasks, Task{ID: "t" + n.ID, NodeID: n.ID, Attempt: 1,
				Status: rapid.SampledFrom([]TaskStatus{TaskQueued, TaskLeased, TaskRunning, TaskSucceeded, TaskFailed, TaskCanceled}).Draw(t, "task")})
		}
		if status == NodeWaitingApproval {
			for _, u := range []string{"bob", "carol"} {
				if rapid.Bool().Draw(t, "decides") {
					st.Approvals = append(st.Approvals, Approval{NodeID: n.ID, UserID: u,
						Decision: rapid.SampledFrom([]string{DecisionApprove, DecisionReject}).Draw(t, "decision")})
				}
			}
		}
	}
	for i := range rapid.IntRange(0, 3).Draw(t, "signals") {
		st.Signals = append(st.Signals, Signal{ID: fmt.Sprintf("s%d", i), Name: rapid.SampledFrom([]string{"go", "deployed"}).Draw(t, "name"),
			Payload: map[string]any{"env": "prod"}, Consumed: rapid.Bool().Draw(t, "consumed")})
	}
	return st
}

// TestReconcileDecisionInvariants checks one Decision on arbitrary states.
func TestReconcileDecisionInvariants(t *testing.T) {
	r, err := NewReconciler()
	if err != nil {
		t.Fatal(err)
	}
	rapid.Check(t, func(t *rapid.T) {
		snap := testSnapshot()
		st := genState(t, snap)
		now := t0.Add(time.Duration(rapid.IntRange(0, 180).Draw(t, "minutes")) * time.Minute)
		d, err := r.Reconcile(snap, st, now)
		if err != nil {
			t.Fatal(err)
		}
		again, _ := r.Reconcile(snap, st, now)
		if !reflect.DeepEqual(d, again) {
			t.Fatal("not deterministic")
		}
		byID := map[string]Node{}
		maxVisit := map[string]int{}
		for _, n := range st.Nodes {
			byID[n.ID] = n
			maxVisit[n.Key] = max(maxVisit[n.Key], n.Visit)
		}
		to := map[string]NodeStatus{}
		for _, tr := range d.Transitions {
			n, ok := byID[tr.NodeID]
			if !ok || !n.Status.Active() || tr.Version != n.Version {
				t.Fatalf("bad transition %+v for %+v", tr, n)
			}
			if _, dup := to[tr.NodeID]; dup {
				t.Fatalf("two transitions for %s", tr.NodeID)
			}
			to[tr.NodeID] = tr.To
		}
		for _, task := range d.EnqueueTasks {
			if to[task.NodeID] != NodeRunning {
				t.Fatalf("task for node %s that does not move to running", task.NodeID)
			}
		}
		for _, c := range d.CreateNodes {
			if c.Visit <= maxVisit[c.Key] {
				t.Fatalf("spawn %s/%d does not follow visit %d", c.Key, c.Visit, maxVisit[c.Key])
			}
			maxVisit[c.Key] = c.Visit
		}
		if d.RunTransition == nil || !d.RunTransition.To.Terminal() {
			return
		}
		if len(d.CreateNodes) > 0 || len(d.EnqueueTasks) > 0 || d.WakeAt != nil {
			t.Fatalf("finished run still starts work: %+v", d)
		}
		for _, n := range st.Nodes {
			if n.Status.Active() && to[n.ID].Active() {
				t.Fatalf("finished run leaves node %s/%d %s", n.Key, n.Visit, to[n.ID])
			}
			if n.Status.Active() && to[n.ID] == "" {
				t.Fatalf("finished run does not touch active node %s/%d", n.Key, n.Visit)
			}
		}
		canceled := map[string]bool{}
		for _, id := range d.CancelTasks {
			canceled[id] = true
		}
		for _, task := range st.Tasks {
			if task.Status.Active() && !canceled[task.ID] {
				t.Fatalf("finished run leaves task %s %s", task.ID, task.Status)
			}
		}
	})
}
