package main

import (
	"encoding/json"
	"fmt"
	"text/tabwriter"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/encoding/protojson"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
)

func newPolicyCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "policy", Short: "Inspect layered policy"}
	var project, workflow, node, source, output string
	explain := &cobra.Command{
		Use:   "explain --project <name> [--workflow <name> [--node <key>]] [--source <source>]",
		Short: "Show each effective policy field, its value and the layer it comes from",
		Args:  cobra.NoArgs,
	}
	newClients := serverFlag(explain)
	explain.Flags().StringVar(&project, "project", "", "project name (required)")
	explain.Flags().StringVar(&workflow, "workflow", "", "add this workflow's policy layer")
	explain.Flags().StringVar(&node, "node", "", "add this node's policy layer (needs --workflow)")
	explain.Flags().StringVar(&source, "source", "", "add the layers Policies set for runs from this source: manual, schedule, issue or tracker")
	explain.Flags().StringVarP(&output, "output", "o", "table", "output format: table or json")
	_ = explain.MarkFlagRequired("project")
	explain.RunE = func(cmd *cobra.Command, _ []string) error {
		c, err := newClients()
		if err != nil {
			return err
		}
		resp, err := c.resources.ExplainPolicy(cmd.Context(), connect.NewRequest(&bloomeryv1.ExplainPolicyRequest{
			Project: project, Workflow: workflow, Node: node, Source: source,
		}))
		if err != nil {
			return rpcError("policy explain", err)
		}
		w := cmd.OutOrStdout()
		switch output {
		case "json":
			raw, err := protojson.MarshalOptions{Multiline: true, Indent: "  "}.Marshal(resp.Msg)
			if err != nil {
				return fmt.Errorf("encode json: %w", err)
			}
			_, err = fmt.Fprintln(w, string(raw))
			return err
		case "table":
		default:
			return fmt.Errorf("unknown output format %q (use table or json)", output)
		}
		tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "FIELD\tVALUE\tSOURCE\tMANDATORY\tMANDATORY SOURCE")
		for _, f := range resp.Msg.GetFields() {
			value := formatValue(f.GetValue())
			if f.GetClamped() {
				value += " (clamped)"
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", f.GetField(), value, f.GetValueLayer(),
				formatValue(f.GetMandatory()), orDefault(f.GetMandatoryLayer(), "-"))
		}
		if err := tw.Flush(); err != nil {
			return err
		}
		if len(resp.Msg.GetFields()) == 0 {
			if _, err := fmt.Fprintln(w, "(no policy fields set)"); err != nil {
				return err
			}
		}
		if v := resp.Msg.GetViolations(); len(v) > 0 {
			_, _ = fmt.Fprintf(w, "\nViolations (%d):\n", len(v))
			for _, x := range v {
				_, _ = fmt.Fprintf(w, "  - %s: %s sets %s, looser than %s set by %s (%s)\n",
					x.GetField(), x.GetLayer(), formatValue(x.GetValue()), formatValue(x.GetLimit()), x.GetLimitLayer(), x.GetOp())
			}
		}
		return nil
	}
	cmd.AddCommand(explain)
	return cmd
}

func newAuditCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "audit", Short: "Inspect the audit log"}
	verify := &cobra.Command{
		Use:   "verify",
		Short: "Recompute the audit hash chain, check signed checkpoints, and report the first broken entry",
		Args:  cobra.NoArgs,
	}
	newClients := serverFlag(verify)
	var asJSON bool
	verify.Flags().BoolVar(&asJSON, "json", false, "print the result as JSON")
	verify.RunE = func(cmd *cobra.Command, _ []string) error {
		c, err := newClients()
		if err != nil {
			return err
		}
		resp, err := c.admin.AuditVerify(cmd.Context(), connect.NewRequest(&bloomeryv1.AuditVerifyRequest{}))
		if err != nil {
			return rpcError("audit verify", err)
		}
		m := resp.Msg
		w := cmd.OutOrStdout()
		if asJSON {
			raw, err := json.MarshalIndent(map[string]any{
				"ok": m.GetOk(), "entries": m.GetEntries(), "lastId": m.GetLastId(), "lastHash": m.GetLastHash(),
				"brokenId": m.GetBrokenId(), "brokenReason": m.GetBrokenReason(), "checkpoints": m.GetCheckpoints(),
			}, "", "  ")
			if err != nil {
				return fmt.Errorf("encode json: %w", err)
			}
			if _, err := fmt.Fprintln(w, string(raw)); err != nil {
				return err
			}
		} else if m.GetOk() {
			if _, err := fmt.Fprintf(w, "audit chain ok: %d entries, %d signed checkpoints, last id %d, last hash %s\n",
				m.GetEntries(), m.GetCheckpoints(), m.GetLastId(), m.GetLastHash()); err != nil {
				return err
			}
		}
		if !m.GetOk() {
			return fmt.Errorf("audit chain broken at entry %d: %s (%d entries verified before it)",
				m.GetBrokenId(), m.GetBrokenReason(), m.GetEntries())
		}
		return nil
	}
	cmd.AddCommand(verify)
	return cmd
}
