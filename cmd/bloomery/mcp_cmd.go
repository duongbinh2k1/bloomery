package main

import (
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/duongbinh2k1/bloomery/pkg/mcp"
)

func newMCPCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "mcp", Short: "Pin, review and list MCP servers (ADR 0025, 0027)", Args: cobra.NoArgs}
	cmd.AddCommand(newMCPPinCmd(), newMCPApproveCmd(), newMCPListCmd())
	return cmd
}

func newMCPPinCmd() *cobra.Command {
	var headerEnv []string
	cmd := &cobra.Command{
		Use:   "pin <url>",
		Short: "List an http MCP server's tools and print their pins",
		Long: `Pin connects to a streamable HTTP MCP server, lists its tools and prints
a toolPins map for its McpServer resource. Review the tools first: once
pinned, the runner's MCP gateway refuses any other tool and fails the task
if a pinned tool's name, description or input schema changes.`,
		Example: `  bloomery mcp pin https://mcp.example.com/mcp --header-env Authorization=JIRA_AUTH`,
		Args:    cobra.ExactArgs(1),
	}
	cmd.Flags().StringArrayVar(&headerEnv, "header-env", nil, "NAME=ENV: send header NAME with the value of $ENV (repeatable)")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		h := http.Header{}
		for _, he := range headerEnv {
			name, env, ok := strings.Cut(he, "=")
			if !ok || name == "" || env == "" {
				return fmt.Errorf("--header-env %q: want NAME=ENV", he)
			}
			v := os.Getenv(env)
			if v == "" {
				return fmt.Errorf("--header-env %s: $%s is not set", name, env)
			}
			h.Set(name, v)
		}
		tools, err := (&mcp.Client{URL: args[0], Headers: h}).ListTools(cmd.Context())
		if err != nil {
			return err
		}
		sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })
		w := cmd.OutOrStdout()
		_, _ = fmt.Fprintln(w, "toolPins:")
		for _, t := range tools {
			pin, err := mcp.Pin(t)
			if err != nil {
				return err
			}
			desc := strings.Join(strings.Fields(t.Description), " ")
			if len(desc) > 80 {
				desc = desc[:77] + "..."
			}
			if _, err := fmt.Fprintf(w, "  %s: %s  # %s\n", t.Name, pin, desc); err != nil {
				return err
			}
		}
		return nil
	}
	return cmd
}
