package engine

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/duongbinh2k1/bloomery/internal/expr"
	"github.com/duongbinh2k1/bloomery/internal/policy"
	"github.com/duongbinh2k1/bloomery/pkg/evidence"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// Reconciler computes the next Decision for a run (DESIGN §9.1). It holds
// only immutable compiled environments, so Reconcile is a pure function of
// its arguments: no I/O, and the current time comes in as now.
type Reconciler struct {
	nodeEnv    *expr.Env
	foreachEnv *expr.Env
	waitEnv    *expr.Env
	policy     *policy.Registry
}

// NewReconciler builds the expression environments.
func NewReconciler() (*Reconciler, error) {
	nodeEnv, err := expr.NewEnv(expr.ContextNode)
	if err != nil {
		return nil, err
	}
	waitEnv, err := expr.NewEnv(expr.ContextWait)
	if err != nil {
		return nil, err
	}
	foreachEnv, err := expr.NewEnv(expr.ContextForeach)
	if err != nil {
		return nil, err
	}
	return &Reconciler{nodeEnv: nodeEnv, foreachEnv: foreachEnv, waitEnv: waitEnv, policy: policy.DefaultRegistry()}, nil
}

// Reconcile returns what should happen next. Calling it again on the same
// inputs returns the same Decision. It returns an error only when the state
// contradicts the snapshot (a programming or data error); workflow failures
// such as a failing expression become node and run failures in the Decision.
func (r *Reconciler) Reconcile(snap Snapshot, st RunState, now time.Time) (Decision, error) {
	b := &builder{r: r, snap: snap, st: st, now: now}
	if err := b.run(); err != nil {
		return Decision{}, err
	}
	return b.d, nil
}

// builder accumulates one Decision.
type builder struct {
	r    *Reconciler
	snap Snapshot
	st   RunState
	now  time.Time
	d    Decision
	// done stops processing once the run has been moved to a terminal state.
	done bool
	// spawned counts visits created in this decision, per node key.
	spawned map[string]int
	// consumed marks signals consumed in this decision.
	consumed map[string]bool
	// tmplEnv renders templates while building a JobSpec (the foreach
	// environment for children); nil means the node environment.
	tmplEnv *expr.Env
}

func (b *builder) run() error {
	run := b.st.Run
	switch {
	case run.Status.Terminal():
		return nil
	case b.st.Parent != nil && b.st.Parent.Status.Terminal():
		// A child ends with its parent (ADR 0044).
		b.finishRun(RunCanceled, &Error{Code: ErrCodeCanceled, Message: "parent run finished"})
		return nil
	case run.Status == RunPending:
		b.d.RunTransition = &RunTransition{Version: run.Version, To: RunRunning}
		b.event(EventRunStarted, b.runSubject(), map[string]any{"runId": run.ID, "workflow": b.snap.Workflow})
		return b.spawn(b.snap.Spec.Start, "", run.TriggeredBy)
	case run.CancelRequested:
		b.finishRun(RunCanceled, &Error{Code: ErrCodeCanceled, Message: orDefault(run.CancelReason, "canceled by request")})
		return nil
	}

	active := b.activeNodes()
	if len(active) == 0 {
		if len(b.st.Nodes) == 0 { // a running run always has its start node; recreate it
			return b.spawn(b.snap.Spec.Start, "", run.TriggeredBy)
		}
		b.succeedRun()
		return nil
	}
	for _, n := range active {
		if b.done {
			break
		}
		spec, ok := b.snap.Spec.Nodes[n.Key]
		if !ok {
			return fmt.Errorf("run %s: node %q is not in the workflow snapshot", run.ID, n.Key)
		}
		if n.Child() {
			if spec.Template == nil {
				return fmt.Errorf("run %s: foreach %q has no template in the snapshot", run.ID, n.Key)
			}
			spec = *spec.Template
		}
		if err := b.step(n, spec); err != nil {
			return err
		}
	}
	return nil
}

func (b *builder) step(n Node, spec api.Node) error {
	switch spec.Type {
	case api.NodeGate:
		return b.stepGate(n, spec)
	case api.NodeHuman:
		return b.stepHuman(n, spec)
	case api.NodeWait:
		return b.stepWait(n, spec)
	case api.NodeAgent, api.NodeScript, api.NodeAction:
		return b.stepTask(n, spec)
	case api.NodeForeach:
		return b.stepForeach(n, spec)
	case api.NodeSubflow:
		return b.stepSubflow(n, spec)
	default:
		if n.Status == NodeReady {
			b.failNode(n, &Error{Code: ErrCodeUnsupported, Message: fmt.Sprintf("node type %q is not supported yet", spec.Type)})
		}
		return nil
	}
}

func (b *builder) stepGate(n Node, spec api.Node) error {
	if n.Status != NodeReady {
		return nil
	}
	if spec.MaxVisits > 0 && n.Visit > spec.MaxVisits {
		b.failNode(n, &Error{Code: ErrCodeMaxVisits,
			Message: fmt.Sprintf("gate %q reached visit %d; maxVisits is %d", n.Key, n.Visit, spec.MaxVisits)})
		return nil
	}
	prg, err := b.r.nodeEnv.CompileBool(spec.When)
	if err != nil {
		b.failNode(n, &Error{Code: ErrCodeExpression, Message: err.Error()})
		return nil
	}
	ok, err := prg.EvalBool(b.vars(n))
	if err != nil {
		b.failNode(n, &Error{Code: ErrCodeExpression, Message: err.Error()})
		return nil
	}
	target := spec.Else
	if ok {
		target = spec.Then
	}
	b.succeed(n, map[string]any{"result": ok, "next": target}, true)
	return b.spawn(target, "", n.TriggeredBy)
}

func (b *builder) stepHuman(n Node, spec api.Node) error {
	switch n.Status {
	case NodeReady:
		b.transition(NodeTransition{NodeID: n.ID, Version: n.Version, To: NodeWaitingApproval, Start: true})
		return nil
	case NodeWaitingApproval:
	default:
		return nil
	}
	var approvedBy []string
	var rejects []Approval
	var form *Approval // the first submitted form wins
	for _, a := range b.st.Approvals {
		if a.NodeID != n.ID {
			continue
		}
		if a.Decision == DecisionReject {
			rejects = append(rejects, a)
		} else if a.Decision == DecisionApprove && !slices.Contains(approvedBy, a.UserID) {
			approvedBy = append(approvedBy, a.UserID)
			if a.Form != nil && (form == nil || a.CreatedAt.Before(form.CreatedAt)) {
				form = &a
			}
		}
	}
	if len(rejects) > 0 {
		return b.reject(n, spec, rejects)
	}
	if len(approvedBy) >= b.requiredApprovals(spec) {
		sort.Strings(approvedBy)
		out := map[string]any{"decision": "approved", "approvedBy": toAny(approvedBy)}
		if form != nil {
			out["form"] = form.Form
		}
		b.succeed(n, out, false)
		return b.next(n, spec)
	}
	return nil
}

// requiredApprovals is the node's count raised to policy approval.minApprovers.
func (b *builder) requiredApprovals(spec api.Node) int {
	need := 1
	if spec.Approvers != nil && spec.Approvers.Count > 0 {
		need = spec.Approvers.Count
	}
	if m, ok := toFloat(b.snap.Policy.Values["approval.minApprovers"]); ok && int(m) > need {
		need = int(m)
	}
	return need
}

func (b *builder) reject(n Node, spec api.Node, rejects []Approval) error {
	sort.SliceStable(rejects, func(i, j int) bool { return rejects[i].CreatedAt.Before(rejects[j].CreatedAt) })
	users := make([]string, 0, len(rejects))
	comments := make([]string, 0, len(rejects))
	for _, a := range rejects {
		users = append(users, a.UserID)
		if strings.TrimSpace(a.Comment) != "" {
			comments = append(comments, strings.TrimSpace(a.Comment))
		}
	}
	feedback := strings.Join(comments, "\n")
	b.transition(NodeTransition{NodeID: n.ID, Version: n.Version, To: NodeRejected, Finish: true,
		Outputs: map[string]any{"decision": "rejected", "rejectedBy": toAny(users), "feedback": feedback}})
	b.nodeEvent(n, NodeRejected)
	b.d.Artifacts = append(b.d.Artifacts, ArtifactSpec{
		NodeID: n.ID, Name: "retro-" + n.Key + ".md", Path: fmt.Sprintf("retro-%s.md", n.Key),
		MediaType: "text/markdown", Content: []byte(retroMarkdown(n, rejects)),
	})

	if spec.OnReject == nil {
		b.failRun(n, &Error{Code: ErrCodeRejected, Message: fmt.Sprintf("%q was rejected by %s", n.Key, strings.Join(users, ", "))})
		return nil
	}
	rejected := 1
	for _, other := range b.st.Nodes {
		if other.Key == n.Key && other.ID != n.ID && other.Status == NodeRejected {
			rejected++
		}
	}
	if rejected > spec.OnReject.MaxRejects {
		b.failRun(n, &Error{Code: ErrCodeMaxRejects,
			Message: fmt.Sprintf("%q was rejected %d times; maxRejects is %d", n.Key, rejected, spec.OnReject.MaxRejects)})
		return nil
	}
	return b.spawn(spec.OnReject.Goto, feedback, n.TriggeredBy)
}

func retroMarkdown(n Node, rejects []Approval) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "# Retro: %s (visit %d)\n\nRejected.\n\n## Comments\n\n", n.Key, n.Visit)
	for _, a := range rejects {
		comment := strings.TrimSpace(a.Comment)
		if comment == "" {
			comment = "(no comment)"
		}
		fmt.Fprintf(&sb, "- **%s**: %s\n", a.UserID, strings.ReplaceAll(comment, "\n", "\n  "))
	}
	return sb.String()
}

func (b *builder) stepWait(n Node, spec api.Node) error {
	timeout, _ := time.ParseDuration(spec.Timeout) // validated at admission; 0 means no timeout
	switch n.Status {
	case NodeReady:
		b.transition(NodeTransition{NodeID: n.ID, Version: n.Version, To: NodeWaitingSignal, Start: true})
		if timeout > 0 {
			b.wakeAt(b.now.Add(timeout))
		}
		return nil
	case NodeWaitingSignal:
	default:
		return nil
	}
	head := b.headCommit()
	for _, sig := range b.st.Signals {
		failing := slices.Contains(spec.FailOn, sig.Name)
		if sig.Consumed || b.consumed[sig.ID] || (sig.Name != spec.Signal && !failing) ||
			!forCommit(sig, head) || !b.signalMatches(n, spec, sig) {
			continue
		}
		if b.consumed == nil {
			b.consumed = map[string]bool{}
		}
		b.consumed[sig.ID] = true
		b.d.ConsumeSignals = append(b.d.ConsumeSignals, SignalConsumption{SignalID: sig.ID, NodeID: n.ID})
		if failing {
			b.failNode(n, &Error{Code: ErrCodeSignalFailed, Message: signalFailure(sig)})
			return nil
		}
		b.succeed(n, map[string]any{"signal": map[string]any{"name": sig.Name, "payload": orEmpty(sig.Payload)}}, false)
		return b.next(n, spec)
	}
	if timeout > 0 && n.StartedAt != nil {
		deadline := n.StartedAt.Add(timeout)
		if !b.now.Before(deadline) {
			b.failNode(n, &Error{Code: ErrCodeTimeout, Message: fmt.Sprintf("no %q signal within %s", spec.Signal, spec.Timeout)})
			return nil
		}
		b.wakeAt(deadline)
	}
	return nil
}

// headCommit is the run branch's head: the commit of the task that pushed
// it last, or the base commit before any did (ADR 0035).
func (b *builder) headCommit() string {
	var last Task
	for _, t := range b.st.Tasks {
		if t.Status == TaskSucceeded && t.Commit != "" && t.Branch == b.st.Run.Branch && t.FinishedAt.After(last.FinishedAt) {
			last = t
		}
	}
	if last.Commit != "" {
		return last.Commit
	}
	return b.snap.BaseCommit
}

// forCommit reports whether sig may count for a run whose head is head: a
// CI result (a ci.* signal naming a sha) counts only for that commit, so a
// result for an earlier push is never taken for the current one (ADR
// 0035). Signals without a sha, such as one a person sent, always count.
func forCommit(sig Signal, head string) bool {
	if !strings.HasPrefix(sig.Name, "ci.") {
		return true
	}
	sha, _ := sig.Payload["sha"].(string)
	return sha == "" || head == "" || sha == head
}

// signalFailure describes a failOn signal for the node's error.
func signalFailure(sig Signal) string {
	msg := fmt.Sprintf("received %s", sig.Name)
	if name, _ := sig.Payload["name"].(string); name != "" {
		msg += fmt.Sprintf(" (%s)", name)
	}
	if u, _ := sig.Payload["url"].(string); u != "" {
		msg += ": " + u
	}
	return msg
}

// signalMatches evaluates the wait's match. An evaluation error (such as a
// missing payload key) means the signal does not match.
func (b *builder) signalMatches(n Node, spec api.Node, sig Signal) bool {
	if spec.Match == "" {
		return true
	}
	prg, err := b.r.waitEnv.CompileBool(spec.Match)
	if err != nil {
		return false
	}
	vars := b.vars(n)
	vars.Signal = map[string]any{"name": sig.Name, "payload": orEmpty(sig.Payload)}
	ok, err := prg.EvalBool(vars)
	return err == nil && ok
}

func (b *builder) stepTask(n Node, spec api.Node) error {
	switch n.Status {
	case NodeReady:
		j, jerr := b.jobSpec(n, spec, 1)
		if jerr != nil {
			b.failNode(n, jerr)
			return nil
		}
		if j.budget.exceeded() {
			b.blockBudget(n, j.budget)
			return nil
		}
		b.transition(NodeTransition{NodeID: n.ID, Version: n.Version, To: NodeRunning, Start: true})
		b.d.EnqueueTasks = append(b.d.EnqueueTasks, TaskSpec{
			NodeID: n.ID, Kind: taskKind(spec.Type), Attempt: 1,
			IdempotencyKey: fmt.Sprintf("%s/%s/1", b.st.Run.ID, n.ID), JobSpec: j.spec,
			ReqHarness: j.reqHarness, ReqIsolation: j.reqIsolation, Pool: j.place.pool, ReqLabels: j.place.labels,
		})
		return nil
	case NodeRunning, NodeWaitingApproval:
	default:
		return nil
	}
	t, ok := b.latestTask(n.ID)
	if !ok {
		return fmt.Errorf("run %s: %s node %s/%d has no task", b.st.Run.ID, n.Status, n.Key, n.Visit)
	}
	switch t.Status {
	case TaskSucceeded:
		if t.ProtectedReview != nil { // ADR 0040
			if n.Status == NodeRunning {
				b.awaitReview(n)
				return nil
			}
			if !b.stepReview(n, t) {
				return nil
			}
			return b.next(n, spec)
		}
		b.succeed(n, orEmpty(t.Outputs), false)
		return b.next(n, spec)
	case TaskFailed:
		b.failNode(n, taskFailure(t, "task failed"))
	case TaskCanceled:
		b.failNode(n, &Error{Code: ErrCodeTaskCanceled, Message: "task was canceled"})
	}
	return nil
}

func taskKind(nodeType string) string {
	switch nodeType {
	case api.NodeScript:
		return TaskKindScript
	case api.NodeAction:
		return TaskKindAction
	default:
		return TaskKindAgent
	}
}

func (b *builder) latestTask(nodeID string) (Task, bool) {
	var best Task
	found := false
	for _, t := range b.st.Tasks {
		if t.NodeID == nodeID && (!found || t.Attempt > best.Attempt) {
			best, found = t, true
		}
	}
	return best, found
}

// next spawns the node's successor; a node without next is terminal.
func (b *builder) next(n Node, spec api.Node) error {
	if spec.Next == "" {
		return nil
	}
	return b.spawn(spec.Next, "", n.TriggeredBy)
}

func (b *builder) spawn(key, feedback, triggeredBy string) error {
	spec, ok := b.snap.Spec.Nodes[key]
	if !ok {
		return fmt.Errorf("run %s: node %q is not in the workflow snapshot", b.st.Run.ID, key)
	}
	visit := 0
	for _, n := range b.st.Nodes {
		if n.Key == key && n.Visit > visit {
			visit = n.Visit
		}
	}
	if b.spawned == nil {
		b.spawned = map[string]int{}
	}
	visit += b.spawned[key] + 1
	b.spawned[key]++
	b.d.CreateNodes = append(b.d.CreateNodes, NodeSpawn{Key: key, Visit: visit, Type: spec.Type, Feedback: feedback, TriggeredBy: triggeredBy})
	return nil
}

func (b *builder) succeed(n Node, outputs map[string]any, start bool) {
	b.transition(NodeTransition{NodeID: n.ID, Version: n.Version, To: NodeSucceeded, Outputs: outputs, Start: start, Finish: true})
	b.nodeEvent(n, NodeSucceeded)
}

// failNode fails the node and, with it, the run (v0.1 has no error branches).
func (b *builder) failNode(n Node, e *Error) {
	b.transition(NodeTransition{NodeID: n.ID, Version: n.Version, To: NodeFailed, Error: e, Start: n.StartedAt == nil, Finish: true})
	b.nodeEvent(n, NodeFailed)
	b.failRun(n, e)
}

func (b *builder) failRun(n Node, e *Error) {
	runErr := *e
	runErr.Node = n.Key
	b.finishRun(RunFailed, &runErr)
}

// finishRun moves the run to a terminal state and cancels what is still active.
func (b *builder) finishRun(to RunStatus, e *Error) {
	touched := map[string]bool{}
	for i, t := range b.d.Transitions {
		touched[t.NodeID] = true
		if t.To.Active() { // e.g. ready→running earlier in this decision; its task is dropped below
			b.d.Transitions[i] = NodeTransition{NodeID: t.NodeID, Version: t.Version, To: NodeCanceled, Start: t.Start, Finish: true}
		}
	}
	for _, n := range b.activeNodes() {
		if !touched[n.ID] {
			b.transition(NodeTransition{NodeID: n.ID, Version: n.Version, To: NodeCanceled, Finish: true})
		}
	}
	for _, t := range b.st.Tasks {
		if t.Status.Active() {
			b.d.CancelTasks = append(b.d.CancelTasks, t.ID)
		}
	}
	b.d.CreateNodes = nil // nothing new starts in a finished run
	b.d.EnqueueTasks = nil
	b.d.StartRuns = nil
	b.d.WakeAt = nil
	b.d.RunTransition = &RunTransition{Version: b.st.Run.Version, To: to, Error: e}
	data := map[string]any{"runId": b.st.Run.ID, "status": string(to)}
	if e != nil {
		data["error"] = map[string]any{"code": e.Code, "message": e.Message, "node": e.Node}
	}
	b.event(EventRunCompleted, b.runSubject(), data)
	b.done = true
}

func (b *builder) transition(t NodeTransition) { b.d.Transitions = append(b.d.Transitions, t) }

func (b *builder) wakeAt(t time.Time) {
	if b.d.WakeAt == nil || t.Before(*b.d.WakeAt) {
		b.d.WakeAt = &t
	}
}

func (b *builder) event(typ, subject string, data map[string]any) {
	b.d.Events = append(b.d.Events, Event{Type: typ, Subject: subject, Data: data})
}

func (b *builder) nodeEvent(n Node, status NodeStatus) {
	b.event(EventNodeCompleted, fmt.Sprintf("run/%s/node/%s/%d", b.st.Run.ID, n.Key, n.Visit),
		map[string]any{"runId": b.st.Run.ID, "node": n.Key, "visit": n.Visit, "status": string(status)})
}

func (b *builder) runSubject() string { return "run/" + b.st.Run.ID }

// activeNodes returns the active nodes in a stable order.
func (b *builder) activeNodes() []Node {
	var out []Node
	for _, n := range b.st.Nodes {
		if n.Status.Active() {
			out = append(out, n)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, c := out[i], out[j]
		if !a.ReadyAt.Equal(c.ReadyAt) {
			return a.ReadyAt.Before(c.ReadyAt)
		}
		if a.Key != c.Key {
			return a.Key < c.Key
		}
		return a.Visit < c.Visit
	})
	return out
}

// vars builds the expression variables for node n (DESIGN §8.3).
func (b *builder) vars(n Node) expr.Vars {
	artifactsByNode := map[string]map[string]any{}
	latestArtifact := map[string]any{}
	for _, a := range b.st.Artifacts {
		entry := map[string]any{"name": a.Name, "path": a.Path, "sha256": a.SHA256}
		if artifactsByNode[a.NodeID] == nil {
			artifactsByNode[a.NodeID] = map[string]any{}
		}
		artifactsByNode[a.NodeID][a.Name] = entry
		latestArtifact[a.Name] = entry
	}
	changesByNode := map[string]*evidence.Changes{}
	for _, t := range b.st.Tasks { // in creation order: the latest succeeded task wins
		if t.Status == TaskSucceeded && t.Changes != nil {
			changesByNode[t.NodeID] = t.Changes
		}
	}
	latest := map[string]Node{}
	for _, x := range b.st.Nodes {
		if x.Child() {
			continue // children are reached through their foreach's outputs.results
		}
		if cur, ok := latest[x.Key]; !ok || x.Visit > cur.Visit {
			latest[x.Key] = x
		}
	}
	nodes := make(map[string]any, len(latest))
	for key, x := range latest {
		arts := artifactsByNode[x.ID]
		if arts == nil {
			arts = map[string]any{}
		}
		nodes[key] = map[string]any{
			"status": string(x.Status), "visit": int64(x.Visit),
			"outputs": orEmpty(x.Outputs), "artifacts": arts, "changes": changesVar(changesByNode[x.ID]),
		}
	}
	var item any
	var index int64
	if n.Child() {
		item, index = b.item(n), int64(*n.ItemIndex)
	}
	return expr.Vars{
		Item:   item,
		Index:  index,
		Inputs: orEmpty(b.st.Run.Inputs),
		Run: map[string]any{"id": b.st.Run.ID, "branch": b.st.Run.Branch, "triggeredBy": b.st.Run.TriggeredBy,
			"commit": b.headCommit()},
		Nodes:     nodes,
		Feedback:  n.Feedback,
		Artifacts: latestArtifact,
		Now:       b.now,
	}
}

// changesVar is what a node's latest succeeded task changed, as CEL sees
// it (ADR 0046): empty for a node that ran no task or changed nothing.
func changesVar(c *evidence.Changes) map[string]any {
	if c == nil {
		c = &evidence.Changes{}
	}
	return map[string]any{"files": toAny(nonNil(c.Files)), "fileCount": int64(c.FileCount),
		"added": c.Added, "deleted": c.Deleted, "truncated": c.Truncated}
}

func orEmpty(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func toAny(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case float64:
		return n, true
	default:
		return 0, false
	}
}

// ErrCodeEngine marks a run the engine could not reconcile (a bug or corrupt state).
const ErrCodeEngine = "engine_error"

// Abort fails a run the engine cannot reconcile, cancelling its active nodes
// and tasks, so a poison run does not loop forever (ADR 0010).
func (r *Reconciler) Abort(snap Snapshot, st RunState, cause string) Decision {
	if st.Run.Status.Terminal() {
		return Decision{}
	}
	b := &builder{r: r, snap: snap, st: st}
	b.finishRun(RunFailed, &Error{Code: ErrCodeEngine, Message: cause})
	return b.d
}
