package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/types/known/structpb"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

func newRunCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "run", Short: "Start and inspect workflow runs"}
	cmd.AddCommand(newRunStartCmd(), newRunGetCmd(), newRunListCmd(), newRunWatchCmd(), newRunCancelCmd(), newRunResumeCmd(), newRunSignalCmd(), newRunArtifactCmd())
	return cmd
}

// parseObject parses a flag holding a JSON object; "" is an empty one.
func parseObject(flag, raw string) (map[string]any, error) {
	m := map[string]any{}
	if raw == "" {
		return m, nil
	}
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil, fmt.Errorf("--%s: %w", flag, err)
	}
	return m, nil
}

// parseInputs adds --input key=value flags to the --inputs-json object. An
// input the workflow declares as a string takes the value as it is; any
// other value is JSON when it parses as JSON, else a string.
func parseInputs(pairs []string, raw string, declared map[string]api.InputSpec) (map[string]any, error) {
	m, err := parseObject("inputs-json", raw)
	if err != nil {
		return nil, err
	}
	for _, p := range pairs {
		k, v, ok := strings.Cut(p, "=")
		if !ok || k == "" {
			return nil, fmt.Errorf("--input %q: want key=value", p)
		}
		m[k] = declared[k].Parse(v)
	}
	return m, nil
}

// declaredInputs returns the inputs workflow declares in project; none when
// the project has no such workflow, which starting the run reports.
func declaredInputs(ctx context.Context, c clients, project, workflow string) (map[string]api.InputSpec, error) {
	resp, err := c.resources.ListWorkflows(ctx, connect.NewRequest(&bloomeryv1.ListWorkflowsRequest{Project: project}))
	if err != nil {
		return nil, rpcError("list workflows", err)
	}
	for _, w := range resp.Msg.GetWorkflows() {
		if w.GetName() != workflow {
			continue
		}
		raw, err := w.GetSpec().MarshalJSON()
		if err != nil {
			return nil, fmt.Errorf("workflow %s: %w", workflow, err)
		}
		spec, err := api.DecodeSpec[api.WorkflowSpec](api.Object{Kind: api.KindWorkflow, Spec: raw})
		if err != nil {
			return nil, fmt.Errorf("workflow %s: %w", workflow, err)
		}
		return spec.Inputs, nil
	}
	return nil, nil
}

func newRunStartCmd() *cobra.Command {
	var project, workflow, inputsJSON, idemKey, output string
	var inputs []string
	var watch bool
	cmd := &cobra.Command{
		Use:   "start",
		Short: "Start a run of a workflow",
		Args:  cobra.NoArgs,
	}
	newClients := serverFlag(cmd)
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		c, err := newClients()
		if err != nil {
			return err
		}
		var declared map[string]api.InputSpec
		if len(inputs) > 0 {
			if declared, err = declaredInputs(cmd.Context(), c, project, workflow); err != nil {
				return err
			}
		}
		values, err := parseInputs(inputs, inputsJSON, declared)
		if err != nil {
			return err
		}
		in, err := structpb.NewStruct(values)
		if err != nil {
			return fmt.Errorf("inputs: %w", err)
		}
		req := connect.NewRequest(&bloomeryv1.StartRunRequest{Project: project, Workflow: workflow, Inputs: in})
		if idemKey != "" {
			req.Header().Set("Idempotency-Key", idemKey)
		}
		resp, err := c.runs.StartRun(cmd.Context(), req)
		if err != nil {
			return rpcError("start run", err)
		}
		if watch {
			return watchRun(cmd, c, resp.Msg.GetRun().GetId(), output)
		}
		return printRun(cmd.OutOrStdout(), resp.Msg.GetRun(), output)
	}
	cmd.Flags().StringVar(&project, "project", "", "project name (required)")
	cmd.Flags().StringVar(&workflow, "workflow", "", "workflow name (required)")
	cmd.Flags().StringArrayVar(&inputs, "input", nil, "run input key=value (repeatable; JSON unless the workflow declares a string)")
	cmd.Flags().StringVar(&inputsJSON, "inputs-json", "", "run inputs as a JSON object")
	cmd.Flags().StringVar(&idemKey, "idempotency-key", "", "makes retries return the same run")
	cmd.Flags().BoolVar(&watch, "watch", false, "follow the run until it finishes")
	cmd.Flags().StringVarP(&output, "output", "o", "table", "output format: table or json")
	_ = cmd.MarkFlagRequired("project")
	_ = cmd.MarkFlagRequired("workflow")
	return cmd
}

func newRunGetCmd() *cobra.Command {
	var output string
	cmd := &cobra.Command{Use: "get <run-id>", Short: "Show a run and its nodes", Args: cobra.ExactArgs(1)}
	newClients := serverFlag(cmd)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		c, err := newClients()
		if err != nil {
			return err
		}
		resp, err := c.runs.GetRun(cmd.Context(), connect.NewRequest(&bloomeryv1.GetRunRequest{Id: args[0]}))
		if err != nil {
			return rpcError("get run", err)
		}
		return printRun(cmd.OutOrStdout(), resp.Msg.GetRun(), output)
	}
	cmd.Flags().StringVarP(&output, "output", "o", "table", "output format: table or json")
	return cmd
}

func newRunArtifactCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "artifact <run-id> <artifact-id>", Short: "Print an artifact of a run (up to 8 MiB)", Args: cobra.ExactArgs(2)}
	newClients := serverFlag(cmd)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		c, err := newClients()
		if err != nil {
			return err
		}
		resp, err := c.runs.GetArtifact(cmd.Context(), connect.NewRequest(&bloomeryv1.GetArtifactRequest{RunId: args[0], Id: args[1]}))
		if err != nil {
			return rpcError("get artifact", err)
		}
		_, err = cmd.OutOrStdout().Write(resp.Msg.GetContent())
		return err
	}
	return cmd
}

func newRunListCmd() *cobra.Command {
	var project, status string
	var limit int
	cmd := &cobra.Command{Use: "list", Short: "List runs, newest first", Args: cobra.NoArgs}
	newClients := serverFlag(cmd)
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		c, err := newClients()
		if err != nil {
			return err
		}
		resp, err := c.runs.ListRuns(cmd.Context(), connect.NewRequest(&bloomeryv1.ListRunsRequest{
			Project: project, Status: status, PageSize: int32(limit)}))
		if err != nil {
			return rpcError("list runs", err)
		}
		tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "ID\tPROJECT\tWORKFLOW\tSTATUS\tTRIGGERED BY\tCREATED")
		for _, r := range resp.Msg.GetRuns() {
			status := r.GetStatus()
			if r.GetHeldReason() != "" {
				status += " (held)"
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", r.GetId(), r.GetProject(), r.GetWorkflow(), status,
				r.GetTriggeredBy(), r.GetCreatedAt().AsTime().Local().Format(time.DateTime))
		}
		return tw.Flush()
	}
	cmd.Flags().StringVar(&project, "project", "", "only this project")
	cmd.Flags().StringVar(&status, "status", "", "only runs in this status")
	cmd.Flags().IntVar(&limit, "limit", 50, "maximum number of runs")
	return cmd
}

func newRunWatchCmd() *cobra.Command {
	var output string
	cmd := &cobra.Command{Use: "watch <run-id>", Short: "Follow a run until it finishes", Args: cobra.ExactArgs(1)}
	newClients := serverFlag(cmd)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		c, err := newClients()
		if err != nil {
			return err
		}
		return watchRun(cmd, c, args[0], output)
	}
	cmd.Flags().StringVarP(&output, "output", "o", "table", "output format: table or json")
	return cmd
}

func watchRun(cmd *cobra.Command, c clients, id, output string) error {
	stream, err := c.runs.WatchRun(cmd.Context(), connect.NewRequest(&bloomeryv1.WatchRunRequest{Id: id}))
	if err != nil {
		return rpcError("watch run", err)
	}
	defer func() { _ = stream.Close() }()
	var last *bloomeryv1.Run
	for stream.Receive() {
		last = stream.Msg().GetRun()
		if err := printRun(cmd.OutOrStdout(), last, output); err != nil {
			return err
		}
		if output != "json" {
			_, _ = fmt.Fprintln(cmd.OutOrStdout())
		}
	}
	if err := stream.Err(); err != nil {
		return rpcError("watch run", err)
	}
	if last != nil && last.GetStatus() != "succeeded" {
		return fmt.Errorf("run %s %s", id, last.GetStatus())
	}
	return nil
}

func newRunCancelCmd() *cobra.Command {
	var reason string
	cmd := &cobra.Command{Use: "cancel <run-id>", Short: "Cancel a run", Args: cobra.ExactArgs(1)}
	newClients := serverFlag(cmd)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		c, err := newClients()
		if err != nil {
			return err
		}
		resp, err := c.runs.CancelRun(cmd.Context(), connect.NewRequest(&bloomeryv1.CancelRunRequest{Id: args[0], Reason: reason}))
		if err != nil {
			return rpcError("cancel run", err)
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "run %s: cancel requested (status %s)\n", args[0], resp.Msg.GetRun().GetStatus())
		return err
	}
	cmd.Flags().StringVar(&reason, "reason", "", "why the run is canceled")
	return cmd
}

func newRunResumeCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "resume <run-id>", Short: "Resume a run the engine held (org-admin, ADR 0067)", Args: cobra.ExactArgs(1)}
	newClients := serverFlag(cmd)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		c, err := newClients()
		if err != nil {
			return err
		}
		resp, err := c.runs.ResumeRun(cmd.Context(), connect.NewRequest(&bloomeryv1.ResumeRunRequest{Id: args[0]}))
		if err != nil {
			return rpcError("resume run", err)
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "run %s: resumed (status %s)\n", args[0], resp.Msg.GetRun().GetStatus())
		return err
	}
	return cmd
}

func newRunSignalCmd() *cobra.Command {
	var payload, idemKey string
	cmd := &cobra.Command{Use: "signal <run-id> <name>", Short: "Send a signal to a run's wait nodes", Args: cobra.ExactArgs(2)}
	newClients := serverFlag(cmd)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		values, err := parseObject("payload", payload)
		if err != nil {
			return err
		}
		p, err := structpb.NewStruct(values)
		if err != nil {
			return fmt.Errorf("--payload: %w", err)
		}
		c, err := newClients()
		if err != nil {
			return err
		}
		req := connect.NewRequest(&bloomeryv1.SendSignalRequest{RunId: args[0], Name: args[1], Payload: p})
		if idemKey != "" {
			req.Header().Set("Idempotency-Key", idemKey)
		}
		resp, err := c.runs.SendSignal(cmd.Context(), req)
		if err != nil {
			return rpcError("send signal", err)
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "signal %s sent to run %s (%s)\n", args[1], args[0], resp.Msg.GetSignalId())
		return err
	}
	cmd.Flags().StringVar(&payload, "payload", "", "signal payload as a JSON object")
	cmd.Flags().StringVar(&idemKey, "idempotency-key", "", "makes retries deliver the signal once")
	return cmd
}

func printRun(w io.Writer, r *bloomeryv1.Run, output string) error {
	if output == "json" {
		raw, err := json.MarshalIndent(runJSON(r), "", "  ")
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(w, string(raw))
		return err
	}
	if output != "table" {
		return fmt.Errorf("unknown output format %q", output)
	}
	_, _ = fmt.Fprintf(w, "Run %s  %s/%s (gen %d)  %s\n", r.GetId(), r.GetProject(), r.GetWorkflow(), r.GetWorkflowGeneration(), strings.ToUpper(r.GetStatus()))
	_, _ = fmt.Fprintf(w, "Triggered by %s  branch %s  cost $%.2f\n", r.GetTriggeredBy(), r.GetBranch(), r.GetCostUsd())
	if src := r.GetSource(); src != "" {
		_, _ = fmt.Fprintf(w, "Started by %s", src)
		if u := r.GetUntrustedInputs(); len(u) > 0 {
			_, _ = fmt.Fprintf(w, "  untrusted inputs: %s", strings.Join(u, ", "))
		}
		_, _ = fmt.Fprintln(w)
	}
	if p := r.GetParentRunId(); p != "" {
		_, _ = fmt.Fprintf(w, "Subflow of run %s\n", p)
	}
	if e := r.GetError(); e != nil {
		_, _ = fmt.Fprintf(w, "Error: [%s] %s (node %s)\n", e.GetCode(), e.GetMessage(), e.GetNode())
	}
	if h := r.GetHeldReason(); h != "" {
		_, _ = fmt.Fprintf(w, "HELD since %s: %s\n  an org-admin can `bloomery run resume %s` once it is fixed\n",
			r.GetHeldAt().AsTime().Local().Format(time.DateTime), h, r.GetId())
	}
	if o := r.GetOutputs(); o != nil {
		raw, _ := json.Marshal(o.AsMap())
		_, _ = fmt.Fprintf(w, "Outputs: %s\n", raw)
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "NODE\tVISIT\tTYPE\tSTATUS\tDETAIL")
	for _, n := range r.GetNodes() {
		detail := ""
		switch {
		case n.GetError() != nil:
			detail = n.GetError().GetMessage()
		case n.GetFeedback() != "":
			detail = "feedback: " + strings.ReplaceAll(n.GetFeedback(), "\n", " / ")
		case n.GetQueuedOn() != nil:
			detail = waitingFor(n.GetQueuedOn())
		case n.GetChildRunId() != "":
			detail = "run " + n.GetChildRunId()
		}
		_, _ = fmt.Fprintf(tw, "%s\t%d\t%s\t%s\t%s\n", nodeName(n), n.GetVisit(), n.GetType(), n.GetStatus(), detail)
	}
	return tw.Flush()
}

// waitingFor says which runner a queued task waits for (ADR 0042).
func waitingFor(p *bloomeryv1.RunnerPlacement) string {
	s := "waiting for a runner in pool " + p.GetPool()
	if l := p.GetLabels(); len(l) > 0 {
		s += " with labels " + strings.Join(l, ", ")
	}
	return s
}

// nodeName is the node key, with [index] for a foreach child.
func nodeName(n *bloomeryv1.NodeInstance) string {
	if n.ItemIndex != nil {
		return fmt.Sprintf("%s[%d]", n.GetKey(), n.GetItemIndex())
	}
	return n.GetKey()
}

// runJSON is the stable JSON shape printed by -o json.
func runJSON(r *bloomeryv1.Run) map[string]any {
	nodes := make([]map[string]any, 0, len(r.GetNodes()))
	for _, n := range r.GetNodes() {
		node := map[string]any{"id": n.GetId(), "key": n.GetKey(), "visit": n.GetVisit(), "type": n.GetType(),
			"status": n.GetStatus(), "feedback": n.GetFeedback(), "outputs": n.GetOutputs().AsMap()}
		if c := n.GetChildRunId(); c != "" {
			node["childRunId"] = c
		}
		if c := n.GetChanges(); c != nil {
			node["changes"] = map[string]any{"files": nonNilStrings(c.GetFiles()), "fileCount": c.GetFileCount(),
				"added": c.GetAdded(), "deleted": c.GetDeleted(), "truncated": c.GetTruncated()}
		}
		if q := n.GetQueuedOn(); q != nil {
			node["queuedOn"] = map[string]any{"pool": q.GetPool(), "labels": q.GetLabels()}
		}
		if e := n.GetError(); e != nil {
			node["error"] = map[string]any{"code": e.GetCode(), "message": e.GetMessage()}
		}
		node["costUsd"] = n.GetCostUsd()
		if n.ItemIndex != nil {
			node["itemIndex"], node["parentId"] = n.GetItemIndex(), n.GetParentId()
		}
		if n.BudgetUsd != nil {
			node["budgetUsd"] = n.GetBudgetUsd()
		}
		nodes = append(nodes, node)
	}
	out := map[string]any{"id": r.GetId(), "project": r.GetProject(), "workflow": r.GetWorkflow(),
		"workflowGeneration": r.GetWorkflowGeneration(), "status": r.GetStatus(), "triggeredBy": r.GetTriggeredBy(),
		"branch": r.GetBranch(), "inputs": r.GetInputs().AsMap(), "nodes": nodes, "costUsd": r.GetCostUsd(),
		"source": r.GetSource(), "untrustedInputs": r.GetUntrustedInputs()}
	if r.BudgetUsd != nil {
		out["budgetUsd"] = r.GetBudgetUsd()
	}
	if p := r.GetParentRunId(); p != "" {
		out["parentRunId"], out["parentNodeId"] = p, r.GetParentNodeId()
	}
	if o := r.GetOutputs(); o != nil {
		out["outputs"] = o.AsMap()
	}
	if e := r.GetError(); e != nil {
		out["error"] = map[string]any{"code": e.GetCode(), "message": e.GetMessage(), "node": e.GetNode()}
	}
	if h := r.GetHeldReason(); h != "" {
		out["heldReason"], out["heldAt"] = h, r.GetHeldAt().AsTime()
	}
	return out
}

func newInboxCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "inbox", Short: "Approvals and blocked budgets waiting for you"}
	cmd.AddCommand(newInboxListCmd(), newInboxDecideCmd(true), newInboxDecideCmd(false), newInboxRaiseBudgetCmd())
	return cmd
}

func newInboxListCmd() *cobra.Command {
	var project string
	cmd := &cobra.Command{Use: "list", Short: "List approvals you may decide and budgets you may raise", Args: cobra.NoArgs}
	newClients := serverFlag(cmd)
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		c, err := newClients()
		if err != nil {
			return err
		}
		resp, err := c.inbox.ListInbox(cmd.Context(), connect.NewRequest(&bloomeryv1.ListInboxRequest{Project: project}))
		if err != nil {
			return rpcError("list inbox", err)
		}
		tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "KIND\tRUN\tPROJECT\tWORKFLOW\tNODE\tVISIT\tROLE\tAPPROVALS\tWAITING SINCE")
		for _, it := range resp.Msg.GetItems() {
			role, approvals := it.GetRole(), fmt.Sprintf("%d/%d", it.GetApprovals(), it.GetRequired())
			if role == "" {
				role = "-"
			}
			switch it.GetKind() {
			case "budget":
				role, approvals = "project-owner", fmt.Sprintf("spent $%.2f", it.GetCostUsd())
			case "protected_change": // ADR 0040: one approval per role
				role = strings.Join(it.GetMissingRoles(), ",")
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%d\t%s\t%s\t%s\n", it.GetKind(), it.GetRunId(), it.GetProject(), it.GetWorkflow(),
				it.GetNodeKey(), it.GetVisit(), role, approvals,
				it.GetWaitingSince().AsTime().Local().Format(time.DateTime))
		}
		if err := tw.Flush(); err != nil {
			return err
		}
		for _, it := range resp.Msg.GetItems() {
			if it.GetKind() == "protected_change" {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "\n%s %s changed protected path(s): %s\n  the diff is artifact protected-changes on the run's Artifacts tab\n",
					it.GetRunId(), it.GetNodeKey(), strings.Join(it.GetFiles(), ", "))
			}
		}
		return printInboxArtifacts(cmd.OutOrStdout(), resp.Msg.GetItems())
	}
	cmd.Flags().StringVar(&project, "project", "", "only this project")
	return cmd
}

func newInboxRaiseBudgetCmd() *cobra.Command {
	var node, comment string
	var usd float64
	cmd := &cobra.Command{Use: "raise-budget <run-id> --usd N [--node KEY]",
		Short: "Raise a node's (or the run's) budget ceiling and unblock it; project owners only", Args: cobra.ExactArgs(1)}
	newClients := serverFlag(cmd)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		c, err := newClients()
		if err != nil {
			return err
		}
		resp, err := c.inbox.RaiseBudget(cmd.Context(), connect.NewRequest(&bloomeryv1.RaiseBudgetRequest{
			RunId: args[0], NodeKey: node, BudgetUsd: usd, Comment: comment}))
		if err != nil {
			return rpcError("raise budget", err)
		}
		what := "run"
		if node != "" {
			what = "node " + node
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "run %s: %s budget raised to $%.2f (status %s)\n", args[0], what, usd, resp.Msg.GetRun().GetStatus())
		return err
	}
	cmd.Flags().Float64Var(&usd, "usd", 0, "the new ceiling in USD")
	cmd.Flags().StringVar(&node, "node", "", "the node to raise; empty raises the run's ceiling")
	cmd.Flags().StringVar(&comment, "comment", "", "why, recorded in the audit log")
	_ = cmd.MarkFlagRequired("usd")
	return cmd
}

func newInboxDecideCmd(approve bool) *cobra.Command {
	var comment string
	use, short := "approve <run-id> <node>", "Approve a waiting node"
	if !approve {
		use, short = "reject <run-id> <node>", "Reject a waiting node (needs --comment)"
	}
	cmd := &cobra.Command{Use: use, Short: short, Args: cobra.ExactArgs(2)}
	newClients := serverFlag(cmd)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		c, err := newClients()
		if err != nil {
			return err
		}
		var run *bloomeryv1.Run
		if approve {
			resp, err := c.inbox.Approve(cmd.Context(), connect.NewRequest(&bloomeryv1.ApproveRequest{RunId: args[0], NodeKey: args[1], Comment: comment}))
			if err != nil {
				return rpcError("approve", err)
			}
			run = resp.Msg.GetRun()
		} else {
			resp, err := c.inbox.Reject(cmd.Context(), connect.NewRequest(&bloomeryv1.RejectRequest{RunId: args[0], NodeKey: args[1], Comment: comment}))
			if err != nil {
				return rpcError("reject", err)
			}
			run = resp.Msg.GetRun()
		}
		verb := "approved"
		if !approve {
			verb = "rejected"
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s %s on run %s (run %s)\n", verb, args[1], args[0], run.GetStatus())
		return err
	}
	cmd.Flags().StringVar(&comment, "comment", "", "comment (required to reject; becomes the feedback)")
	return cmd
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// printInboxArtifacts lists, once per run, the artifacts the decisions are
// about, with the command that prints one.
func printInboxArtifacts(w io.Writer, items []*bloomeryv1.InboxItem) error {
	seen := map[string]bool{}
	for _, it := range items {
		if len(it.GetArtifacts()) == 0 || seen[it.GetRunId()] {
			continue
		}
		seen[it.GetRunId()] = true
		if _, err := fmt.Fprintf(w, "\nArtifacts of run %s (bloomery run artifact %s <id>):\n", it.GetRunId(), it.GetRunId()); err != nil {
			return err
		}
		for _, a := range it.GetArtifacts() {
			node := a.GetNodeKey()
			if a.ItemIndex != nil {
				node = fmt.Sprintf("%s[%d]", node, a.GetItemIndex())
			}
			if _, err := fmt.Fprintf(w, "  %s  %s  %s (%d bytes)\n", a.GetId(), node, a.GetPath(), a.GetSize()); err != nil {
				return err
			}
		}
	}
	return nil
}
