package main

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
)

func newKnowledgeCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "knowledge", Short: "Search the documents of knowledge sources and see their sync state (ADR 0026)", Args: cobra.NoArgs}
	cmd.AddCommand(newKnowledgeSearchCmd(), newKnowledgeListCmd(), newKnowledgeSyncCmd())
	return cmd
}

func newKnowledgeSearchCmd() *cobra.Command {
	var (
		project, output string
		sources         []string
		limit           int
	)
	cmd := &cobra.Command{
		Use:   "search <query> --project <project>",
		Short: "Search what a project's agents may read",
		Long: `Search returns the passages that best match the query among the knowledge
sources the project may read: those of its scopes and those shared with
it, narrowed by policy knowledge.allowedSources and
knowledge.maxClassification. You must be allowed to start runs in the
project. Words are matched as written (no stemming); "quoted phrases",
-excluded words and "or" work as in a web search.`,
		Example: `  bloomery knowledge search --project core-gl "payment retries"
  bloomery knowledge search --project core-gl --source adrs -o json "event sourcing"`,
		Args: cobra.ExactArgs(1),
	}
	newClients := serverFlag(cmd)
	cmd.Flags().StringVar(&project, "project", "", "project whose permissions apply")
	cmd.Flags().StringSliceVar(&sources, "source", nil, "search only these sources (repeatable)")
	cmd.Flags().IntVar(&limit, "limit", 0, "number of passages (default 8, at most 50)")
	cmd.Flags().StringVarP(&output, "output", "o", "text", "output format: text or json")
	_ = cmd.MarkFlagRequired("project")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		c, err := newClients()
		if err != nil {
			return err
		}
		resp, err := c.knowledge.SearchKnowledge(cmd.Context(), connect.NewRequest(&bloomeryv1.SearchKnowledgeRequest{
			Project: project, Query: args[0], Sources: sources, Limit: int32(limit)})) //nolint:gosec // the server bounds it
		if err != nil {
			return rpcError("search knowledge", err)
		}
		if output == "json" {
			return printJSON(cmd.OutOrStdout(), resp.Msg)
		}
		return printPassages(cmd.OutOrStdout(), resp.Msg.GetPassages())
	}
	return cmd
}

func printPassages(w io.Writer, ps []*bloomeryv1.KnowledgePassage) error {
	if len(ps) == 0 {
		_, err := fmt.Fprintln(w, "No passages match.")
		return err
	}
	for i, p := range ps {
		where := p.GetSource() + ":" + p.GetDocumentId()
		if p.GetUri() != "" {
			where += " (" + p.GetUri() + ")"
		}
		if _, err := fmt.Fprintf(w, "%d. %s\n   %s\n\n%s\n\n", i+1, p.GetHeading(), where, indent(p.GetText(), "   ")); err != nil {
			return err
		}
	}
	return nil
}

func indent(s, prefix string) string {
	return prefix + strings.ReplaceAll(s, "\n", "\n"+prefix)
}

func printJSON(w io.Writer, m proto.Message) error {
	raw, err := protojson.MarshalOptions{Multiline: true, Indent: "  "}.Marshal(m)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, string(raw))
	return err
}

func newKnowledgeListCmd() *cobra.Command {
	var project string
	cmd := &cobra.Command{
		Use:   "list --project <project>",
		Short: "List the knowledge sources a project sees, whether it may read them, and their sync state",
		Args:  cobra.NoArgs,
	}
	newClients := serverFlag(cmd)
	cmd.Flags().StringVar(&project, "project", "", "project")
	_ = cmd.MarkFlagRequired("project")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		c, err := newClients()
		if err != nil {
			return err
		}
		resp, err := c.knowledge.ListKnowledgeSources(cmd.Context(), connect.NewRequest(&bloomeryv1.ListKnowledgeSourcesRequest{Project: project}))
		if err != nil {
			return rpcError("list knowledge sources", err)
		}
		tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "NAME\tSCOPE\tCONNECTOR\tCLASSIFICATION\tDOCUMENTS\tLAST SYNC\tREADABLE")
		for _, s := range resp.Msg.GetSources() {
			last := "never"
			if s.GetLastSyncedAt() != nil {
				last = s.GetLastSyncedAt().AsTime().Local().Format(time.DateTime)
			}
			if s.GetLastError() != "" {
				last += " (error: " + s.GetLastError() + ")"
			}
			readable := "yes"
			if s.GetDenied() != "" {
				readable = "no: " + s.GetDenied()
			}
			scope := s.GetScope()
			if s.GetShared() {
				scope += " (shared)"
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\t%s\n", s.GetName(), scope, s.GetConnector(), s.GetClassification(),
				s.GetDocuments(), last, readable)
		}
		return tw.Flush()
	}
	return cmd
}

func newKnowledgeSyncCmd() *cobra.Command {
	var scope string
	cmd := &cobra.Command{
		Use:     "sync <name> --scope <scope>",
		Short:   "Read a knowledge source again now instead of at its next interval",
		Example: `  bloomery knowledge sync handbook --scope unit/payments`,
		Args:    cobra.ExactArgs(1),
	}
	newClients := serverFlag(cmd)
	cmd.Flags().StringVar(&scope, "scope", "", "the source's scope: org, unit/<path> or project/<name>")
	_ = cmd.MarkFlagRequired("scope")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		c, err := newClients()
		if err != nil {
			return err
		}
		if _, err := c.knowledge.SyncKnowledgeSource(cmd.Context(), connect.NewRequest(&bloomeryv1.SyncKnowledgeSourceRequest{Scope: scope, Name: args[0]})); err != nil {
			return rpcError("sync knowledge source", err)
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "Knowledge source %s/%s will be read again within seconds.\n", scope, args[0])
		return err
	}
	return cmd
}
