package main

import (
	"fmt"
	"text/tabwriter"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
)

func newIdentityCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "identity", Short: "Link your SCM login so issues and comments can start runs as you (ADR 0029)", Args: cobra.NoArgs}
	cmd.AddCommand(newIdentityLinkCmd(), newIdentityListCmd(), newIdentityUnlinkCmd())
	return cmd
}

func newIdentityLinkCmd() *cobra.Command {
	var login string
	cmd := &cobra.Command{
		Use:   "link <provider> --login <login>",
		Short: "Get a one-time code that links your login on an SCM to your Bloomery user",
		Long: `Link prints a command to post, as that login, in a comment on any issue or
pull request of a repository connected to a Bloomery project. The code is
valid for 15 minutes and only for the login given here, so posting it
publicly is safe. Until your login is linked, labels and /bloomery
commands you post start nothing.`,
		Example: `  bloomery identity link github --login octocat`,
		Args:    cobra.ExactArgs(1),
	}
	newClients := serverFlag(cmd)
	cmd.Flags().StringVar(&login, "login", "", "your login on the provider")
	_ = cmd.MarkFlagRequired("login")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		c, err := newClients()
		if err != nil {
			return err
		}
		resp, err := c.identity.CreateLinkCode(cmd.Context(), connect.NewRequest(&bloomeryv1.CreateLinkCodeRequest{Provider: args[0], Login: login}))
		if err != nil {
			return rpcError("create link code", err)
		}
		m := resp.Msg
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "As %s, comment this on an issue of a connected %s repository (valid until %s):\n\n  %s\n",
			m.GetLogin(), args[0], m.GetExpiresAt().AsTime().Local().Format(time.Kitchen), m.GetCommand())
		return err
	}
	return cmd
}

func newIdentityListCmd() *cobra.Command {
	var all bool
	cmd := &cobra.Command{Use: "list [--all]", Short: "List your identity links (everyone's with --all, org-admin)", Args: cobra.NoArgs}
	newClients := serverFlag(cmd)
	cmd.Flags().BoolVar(&all, "all", false, "every user's links (org-admin)")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		c, err := newClients()
		if err != nil {
			return err
		}
		resp, err := c.identity.ListLinks(cmd.Context(), connect.NewRequest(&bloomeryv1.ListLinksRequest{All: all}))
		if err != nil {
			return rpcError("list identity links", err)
		}
		tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "PROVIDER\tLOGIN\tUSER\tLINKED")
		for _, l := range resp.Msg.GetLinks() {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", l.GetProvider(), l.GetLogin(), l.GetUser(), l.GetLinkedAt().AsTime().Format(time.RFC3339))
		}
		return tw.Flush()
	}
	return cmd
}

func newIdentityUnlinkCmd() *cobra.Command {
	var user string
	cmd := &cobra.Command{
		Use:   "unlink <provider> [--user <user>]",
		Short: "Remove your link on a provider (an org-admin may remove anyone's)",
		Args:  cobra.ExactArgs(1),
	}
	newClients := serverFlag(cmd)
	cmd.Flags().StringVar(&user, "user", "", "whose link to remove (org-admin); default yours")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		c, err := newClients()
		if err != nil {
			return err
		}
		resp, err := c.identity.Unlink(cmd.Context(), connect.NewRequest(&bloomeryv1.UnlinkRequest{Provider: args[0], User: user}))
		if err != nil {
			return rpcError("unlink", err)
		}
		l := resp.Msg.GetLink()
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "unlinked %s login %s from %s\n", l.GetProvider(), l.GetLogin(), l.GetUser())
		return err
	}
	return cmd
}
