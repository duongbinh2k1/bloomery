package main

import (
	"fmt"
	"strings"
	"text/tabwriter"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
)

func newMCPApproveCmd() *cobra.Command {
	var scope string
	cmd := &cobra.Command{
		Use:   "approve <name> --scope <scope>",
		Short: "Approve the current spec of an McpServer",
		Long: `Approve lets runs use the McpServer's current spec (transport, URL or
command, tool pins). Only an owner listed in spec.owners (or, with none,
someone who may apply resources at the scope) may approve, and never whoever
wrote its current revision (ADR 0027).`,
		Args: cobra.ExactArgs(1),
	}
	newClients := serverFlag(cmd)
	cmd.Flags().StringVar(&scope, "scope", "", "org, unit/<path> or project/<name>")
	_ = cmd.MarkFlagRequired("scope")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		c, err := newClients()
		if err != nil {
			return err
		}
		resp, err := c.resources.ApproveMcpServer(cmd.Context(), connect.NewRequest(&bloomeryv1.ApproveMcpServerRequest{Scope: scope, Name: args[0]}))
		if err != nil {
			return rpcError("approve MCP server "+args[0], err)
		}
		s := resp.Msg.GetServer()
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "McpServer %s/%s %s %s by %s\n", s.GetScope(), s.GetName(), s.GetDigest(), s.GetState(), s.GetApprovedBy())
		return err
	}
	return cmd
}

func newMCPListCmd() *cobra.Command {
	var scope string
	cmd := &cobra.Command{
		Use:   "list [--scope <scope>]",
		Short: "List McpServers with the review state of their current spec",
		Args:  cobra.NoArgs,
	}
	newClients := serverFlag(cmd)
	cmd.Flags().StringVar(&scope, "scope", "", "only this scope")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		c, err := newClients()
		if err != nil {
			return err
		}
		resp, err := c.resources.ListMcpServers(cmd.Context(), connect.NewRequest(&bloomeryv1.ListMcpServersRequest{Scope: scope}))
		if err != nil {
			return rpcError("list MCP servers", err)
		}
		tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "SCOPE\tNAME\tTARGET\tTOOLS\tSTATE\tAUTHOR\tAPPROVED BY")
		for _, s := range resp.Msg.GetServers() {
			target := s.GetUrl()
			if s.GetTransport() == "stdio" {
				target = strings.Join(s.GetCommand(), " ")
			}
			tools := "any"
			if len(s.GetTools()) > 0 {
				tools = strings.Join(s.GetTools(), ",")
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", s.GetScope(), s.GetName(), target, tools, s.GetState(), s.GetAuthor(), s.GetApprovedBy())
		}
		return tw.Flush()
	}
	return cmd
}
