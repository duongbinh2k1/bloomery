package main

import (
	"fmt"
	"strconv"
	"text/tabwriter"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
)

// newEventsCmd is `bloomery events deliveries|redeliver` (DESIGN §21).
func newEventsCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "events", Short: "Inspect and retry event deliveries to sinks (org-admin)"}
	cmd.AddCommand(newDeliveriesCmd(), newRedeliverCmd())
	return cmd
}

func newDeliveriesCmd() *cobra.Command {
	var status, sink string
	var before int64
	var size int32
	cmd := &cobra.Command{Use: "deliveries", Short: "List event deliveries, newest first", Args: cobra.NoArgs}
	newClients := serverFlag(cmd)
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		c, err := newClients()
		if err != nil {
			return err
		}
		resp, err := c.admin.ListDeliveries(cmd.Context(), connect.NewRequest(&bloomeryv1.ListDeliveriesRequest{
			Status: status, Sink: sink, Before: before, PageSize: size}))
		if err != nil {
			return rpcError("list deliveries", err)
		}
		tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "ID\tSINK\tEVENT\tSUBJECT\tSTATUS\tATTEMPTS\tNEXT/FINISHED\tLAST ERROR")
		for _, d := range resp.Msg.GetDeliveries() {
			when := d.GetNextAttemptAt()
			if d.GetFinishedAt() != nil {
				when = d.GetFinishedAt()
			}
			_, _ = fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%d\t%s\t%s\n", d.GetId(), d.GetSink(), d.GetEventType(), d.GetSubject(),
				d.GetStatus(), d.GetAttempts(), when.AsTime().Local().Format(time.DateTime), d.GetLastError())
		}
		return tw.Flush()
	}
	cmd.Flags().StringVar(&status, "status", "", "pending, succeeded or failed")
	cmd.Flags().StringVar(&sink, "sink", "", "only this sink")
	cmd.Flags().Int64Var(&before, "before", 0, "page backwards from this id")
	cmd.Flags().Int32Var(&size, "page-size", 50, "at most this many")
	return cmd
}

func newRedeliverCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "redeliver <delivery-id>", Short: "Queue a delivery for another attempt now", Args: cobra.ExactArgs(1)}
	newClients := serverFlag(cmd)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		id, err := strconv.ParseInt(args[0], 10, 64)
		if err != nil {
			return fmt.Errorf("delivery id %q is not a number", args[0])
		}
		c, err := newClients()
		if err != nil {
			return err
		}
		if _, err := c.admin.Redeliver(cmd.Context(), connect.NewRequest(&bloomeryv1.RedeliverRequest{Id: id})); err != nil {
			return rpcError("redeliver", err)
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "delivery %d queued\n", id)
		return err
	}
	return cmd
}
