package main

import (
	"encoding/csv"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/timestamppb"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
)

func newReportCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "report", Short: "Reports for registers and audits", Args: cobra.NoArgs}
	cmd.AddCommand(newReportInventoryCmd())
	return cmd
}

func newReportInventoryCmd() *cobra.Command {
	var project, since, until, output string
	cmd := &cobra.Command{Use: "inventory", Short: "List the harnesses, models, Skills and MCP servers tasks used (ADR 0049)",
		Args: cobra.NoArgs,
		Long: `Lists what the signed task attestations of a period name, per project:
harnesses with their version, models with the providers the gateway
routed them to, and Skills and MCP servers by digest with who approved
them. Without --project it covers every project and needs org-admin.`,
		Example: `  bloomery report inventory --since 2026-01-01 --until 2026-07-01 -o csv > ai-register.csv
  bloomery report inventory --project shop --since 2026-11-01`}
	newClients := serverFlag(cmd)
	cmd.Flags().StringVar(&project, "project", "", "project (default: every project, needs org-admin)")
	cmd.Flags().StringVar(&since, "since", "", "start of the period, inclusive: YYYY-MM-DD (UTC) or RFC 3339")
	cmd.Flags().StringVar(&until, "until", "", "end of the period, exclusive: YYYY-MM-DD (UTC) or RFC 3339")
	cmd.Flags().StringVarP(&output, "output", "o", "table", "output format: table, csv or json")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		req := &bloomeryv1.AIInventoryRequest{Project: project}
		var err error
		if req.Since, err = reportTime("since", since); err != nil {
			return err
		}
		if req.Until, err = reportTime("until", until); err != nil {
			return err
		}
		if output != "table" && output != "csv" && output != "json" {
			return fmt.Errorf("--output must be table, csv or json, not %q", output)
		}
		c, err := newClients()
		if err != nil {
			return err
		}
		resp, err := c.metrics.AIInventory(cmd.Context(), connect.NewRequest(req))
		if err != nil {
			return rpcError("ai inventory", err)
		}
		w := cmd.OutOrStdout()
		switch output {
		case "json":
			raw, err := protojson.MarshalOptions{Multiline: true}.Marshal(resp.Msg)
			if err != nil {
				return fmt.Errorf("encode inventory: %w", err)
			}
			_, err = fmt.Fprintln(w, string(raw))
			return err
		case "csv":
			return inventoryCSV(w, resp.Msg.GetItems())
		default:
			return inventoryTable(w, resp.Msg.GetItems())
		}
	}
	return cmd
}

// reportTime parses a --since or --until value; empty means unbounded.
func reportTime(flag, v string) (*timestamppb.Timestamp, error) {
	if v == "" {
		return nil, nil
	}
	for _, layout := range []string{time.DateOnly, time.RFC3339} {
		if t, err := time.Parse(layout, v); err == nil {
			return timestamppb.New(t), nil
		}
	}
	return nil, fmt.Errorf("--%s %q: want YYYY-MM-DD or RFC 3339", flag, v)
}

// inventoryVersion is what identifies an item's version in a listing.
func inventoryVersion(it *bloomeryv1.InventoryItem) string {
	if it.GetKind() == "model" {
		return strings.Join(it.GetProviders(), ",")
	}
	return it.GetVersion()
}

func inventoryTable(w io.Writer, items []*bloomeryv1.InventoryItem) error {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "PROJECT\tKIND\tNAME\tVERSION/PROVIDERS\tSOURCE\tTASKS\tRUNS\tLAST USED\tAPPROVED")
	for _, it := range items {
		approved := "-"
		if as := it.GetApprovals(); len(as) > 0 {
			parts := make([]string, 0, len(as))
			for _, a := range as {
				parts = append(parts, a.GetApprovedBy()+"@"+a.GetScope()+" "+a.GetApprovedAt().AsTime().Format(time.DateOnly))
			}
			approved = strings.Join(parts, ", ")
		} else if k := it.GetKind(); k != "skill" && k != "mcp" {
			approved = ""
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%d\t%d\t%s\t%s\n", it.GetProject(), it.GetKind(), it.GetName(),
			orDash(inventoryVersion(it)), orDash(it.GetSource()), it.GetTasks(), it.GetRuns(), it.GetLastUsed().AsTime().Format(time.RFC3339), approved)
	}
	return tw.Flush()
}

// inventoryCSV writes one row per item and approval, so a register can be
// filtered by approver; an item without approvals has one row.
func inventoryCSV(w io.Writer, items []*bloomeryv1.InventoryItem) error {
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"project", "kind", "name", "version", "providers", "tasks", "runs", "first_used", "last_used",
		"approval_scope", "approved_by", "approved_at", "source"})
	for _, it := range items {
		row := []string{it.GetProject(), it.GetKind(), it.GetName(), it.GetVersion(), strings.Join(it.GetProviders(), ";"),
			strconv.FormatInt(it.GetTasks(), 10), strconv.FormatInt(it.GetRuns(), 10),
			it.GetFirstUsed().AsTime().Format(time.RFC3339), it.GetLastUsed().AsTime().Format(time.RFC3339)}
		if len(it.GetApprovals()) == 0 {
			_ = cw.Write(append(row, "", "", "", it.GetSource()))
			continue
		}
		for _, a := range it.GetApprovals() {
			_ = cw.Write(append(row[:len(row):len(row)], a.GetScope(), a.GetApprovedBy(), a.GetApprovedAt().AsTime().Format(time.RFC3339), it.GetSource()))
		}
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		return fmt.Errorf("write csv: %w", err)
	}
	return nil
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
