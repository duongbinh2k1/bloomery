package main

import (
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
)

// newRunnerTokenCmd is `bloomery runner-token create` (DESIGN §12.1).
func newRunnerTokenCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "runner-token", Short: "Manage runner join tokens"}
	create := &cobra.Command{
		Use:   "create",
		Short: "Create a single-use token a new runner registers with (org-admin)",
		Args:  cobra.NoArgs,
	}
	newClients := serverFlag(create)
	var pool string
	var ttl time.Duration
	create.Flags().StringVar(&pool, "pool", "", "runner pool (default \"default\")")
	create.Flags().DurationVar(&ttl, "ttl", time.Hour, "how long the token stays valid (at most 168h)")
	create.RunE = func(cmd *cobra.Command, _ []string) error {
		c, err := newClients()
		if err != nil {
			return err
		}
		resp, err := c.admin.CreateJoinToken(cmd.Context(), connect.NewRequest(&bloomeryv1.CreateJoinTokenRequest{
			Pool: pool, TtlSeconds: int64(ttl / time.Second)}))
		if err != nil {
			return rpcError("runner-token create", err)
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s\n# expires %s; shown once\n", resp.Msg.GetToken(),
			resp.Msg.GetExpiresAt().AsTime().Format(time.RFC3339))
		return err
	}
	cmd.AddCommand(create)
	return cmd
}

// newRunnersCmd is `bloomery runners list|revoke`.
func newRunnersCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "runners", Short: "List and revoke runners (org-admin)"}
	list := &cobra.Command{Use: "list", Short: "List registered runners", Args: cobra.NoArgs}
	listClients := serverFlag(list)
	list.RunE = func(cmd *cobra.Command, _ []string) error {
		c, err := listClients()
		if err != nil {
			return err
		}
		resp, err := c.admin.ListRunners(cmd.Context(), connect.NewRequest(&bloomeryv1.ListRunnersRequest{}))
		if err != nil {
			return rpcError("runners list", err)
		}
		tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "ID\tNAME\tPOOL\tLABELS\tISOLATION\tHARNESSES\tLAST SEEN\tSTATE")
		for _, r := range resp.Msg.GetRunners() {
			state := "active"
			if r.GetRevoked() {
				state = "revoked"
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.GetId(), r.GetName(), r.GetPool(), strings.Join(r.GetLabels(), ","), r.GetIsolation(),
				strings.Join(r.GetHarnesses(), ","), r.GetLastSeenAt().AsTime().Format(time.RFC3339), state)
		}
		return tw.Flush()
	}
	revoke := &cobra.Command{Use: "revoke RUNNER_ID", Short: "Invalidate a runner's credential", Args: cobra.ExactArgs(1)}
	revokeClients := serverFlag(revoke)
	revoke.RunE = func(cmd *cobra.Command, args []string) error {
		c, err := revokeClients()
		if err != nil {
			return err
		}
		if _, err := c.admin.RevokeRunner(cmd.Context(), connect.NewRequest(&bloomeryv1.RevokeRunnerRequest{RunnerId: args[0]})); err != nil {
			return rpcError("runners revoke", err)
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "runner %s revoked\n", args[0])
		return err
	}
	cmd.AddCommand(list, revoke)
	return cmd
}
