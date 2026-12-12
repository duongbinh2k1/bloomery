package main

import (
	"fmt"
	"text/tabwriter"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
)

func newScheduleCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "schedule", Short: "Inspect a project's scheduled runs (ADR 0036)", Args: cobra.NoArgs,
		Long: `Schedules are set in a Project's spec.schedules and applied with
bloomery apply; runs start as the user who applied the project.`}
	cmd.AddCommand(newScheduleListCmd())
	return cmd
}

func newScheduleListCmd() *cobra.Command {
	var project string
	cmd := &cobra.Command{Use: "list --project <project>", Short: "List a project's schedules with their next and last slots", Args: cobra.NoArgs,
		Example: `  bloomery schedule list --project shop`}
	newClients := serverFlag(cmd)
	cmd.Flags().StringVar(&project, "project", "", "project")
	_ = cmd.MarkFlagRequired("project")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		c, err := newClients()
		if err != nil {
			return err
		}
		resp, err := c.runs.ListSchedules(cmd.Context(), connect.NewRequest(&bloomeryv1.ListSchedulesRequest{Project: project}))
		if err != nil {
			return rpcError("list schedules", err)
		}
		tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "NAME\tWORKFLOW\tCRON\tOWNER\tNEXT\tLAST")
		for _, s := range resp.Msg.GetSchedules() {
			cron := s.GetCron()
			if tz := s.GetTimezone(); tz != "" {
				cron += " (" + tz + ")"
			}
			next := "-"
			if s.GetNextSlot() != nil {
				next = s.GetNextSlot().AsTime().Format(time.RFC3339)
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", s.GetName(), s.GetWorkflow(), cron, s.GetOwner(), next, lastFire(s.GetLast()))
		}
		return tw.Flush()
	}
	return cmd
}

// lastFire describes a schedule's latest slot.
func lastFire(f *bloomeryv1.ScheduleFire) string {
	if f == nil {
		return "-"
	}
	out := f.GetSlot().AsTime().Format(time.RFC3339) + " " + f.GetOutcome()
	if id := f.GetRunId(); id != "" {
		out += " " + id
		if st := f.GetRunStatus(); st != "" {
			out += " (" + st + ")"
		}
	}
	if d := f.GetDetail(); d != "" {
		out += ": " + d
	}
	return out
}
