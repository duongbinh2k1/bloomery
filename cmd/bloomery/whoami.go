package main

import (
	"fmt"
	"io"
	"strings"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
)

// newWhoAmICmd is `bloomery whoami`: who the server takes the caller for,
// and the identity provider groups it sees (ADR 0043).
func newWhoAmICmd() *cobra.Command {
	cmd := &cobra.Command{Use: "whoami", Short: "Show the user, sign-in method and groups the server sees", Args: cobra.NoArgs}
	clients := serverFlag(cmd)
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		c, err := clients()
		if err != nil {
			return err
		}
		resp, err := c.auth.WhoAmI(cmd.Context(), connect.NewRequest(&bloomeryv1.WhoAmIRequest{}))
		if err != nil {
			return rpcError("whoami", err)
		}
		printWhoAmI(cmd.OutOrStdout(), resp.Msg)
		return nil
	}
	return cmd
}

func printWhoAmI(w io.Writer, m *bloomeryv1.WhoAmIResponse) {
	groups := "-"
	if len(m.GetGroups()) > 0 {
		groups = strings.Join(m.GetGroups(), ", ")
	}
	_, _ = fmt.Fprintf(w, "user:      %s\nmethod:    %s\norg-admin: %t\ngroups:    %s\n", m.GetUser(), m.GetMethod(), m.GetOrgAdmin(), groups)
}
