package main

import (
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
)

func newLessonCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "lesson", Short: "Review the lessons agents propose before they become shared knowledge (ADR 0026)", Args: cobra.NoArgs}
	cmd.AddCommand(newLessonListCmd(), newLessonShowCmd(), newLessonDecideCmd(true), newLessonDecideCmd(false))
	return cmd
}

func newLessonListCmd() *cobra.Command {
	var state, scope, output string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List lessons you may decide or whose project you work in, newest first",
		Example: `  bloomery lesson list --state pending
  bloomery lesson list --scope unit/payments --state approved`,
		Args: cobra.NoArgs,
	}
	newClients := serverFlag(cmd)
	cmd.Flags().StringVar(&state, "state", "", "pending, approved or rejected (default: any)")
	cmd.Flags().StringVar(&scope, "scope", "", "only lessons for this scope: org, unit/<path> or project/<name>")
	cmd.Flags().StringVarP(&output, "output", "o", "text", "output format: text or json")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		c, err := newClients()
		if err != nil {
			return err
		}
		resp, err := c.knowledge.ListLessons(cmd.Context(), connect.NewRequest(&bloomeryv1.ListLessonsRequest{State: state, Scope: scope}))
		if err != nil {
			return rpcError("list lessons", err)
		}
		if output == "json" {
			return printJSON(cmd.OutOrStdout(), resp.Msg)
		}
		tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "ID\tSTATE\tSCOPE\tFROM\tPROPOSED\tTITLE\tYOU MAY DECIDE")
		for _, l := range resp.Msg.GetLessons() {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s/%s\t%s\t%s\t%s\n", l.GetId(), l.GetState(), l.GetScope(), l.GetProject(),
				l.GetNodeKey(), l.GetCreatedAt().AsTime().Local().Format(time.DateTime), l.GetTitle(), yesNo(l.GetCanDecide()))
		}
		return tw.Flush()
	}
	return cmd
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func newLessonShowCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "show <id>", Short: "Print a lesson in full, with where it comes from", Args: cobra.ExactArgs(1)}
	newClients := serverFlag(cmd)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		c, err := newClients()
		if err != nil {
			return err
		}
		resp, err := c.knowledge.ListLessons(cmd.Context(), connect.NewRequest(&bloomeryv1.ListLessonsRequest{}))
		if err != nil {
			return rpcError("list lessons", err)
		}
		for _, l := range resp.Msg.GetLessons() {
			if l.GetId() == args[0] {
				return printLesson(cmd.OutOrStdout(), l)
			}
		}
		return fmt.Errorf("lesson %s not found among the lessons you may see", args[0])
	}
	return cmd
}

func printLesson(w io.Writer, l *bloomeryv1.Lesson) error {
	decided := ""
	if l.GetDecidedBy() != "" {
		decided = fmt.Sprintf("Decided:  %s by %s on %s", l.GetState(), l.GetDecidedBy(), l.GetDecidedAt().AsTime().Local().Format(time.DateTime))
		if l.GetComment() != "" {
			decided += " (" + l.GetComment() + ")"
		}
		decided += "\n"
	}
	_, err := fmt.Fprintf(w, "%s\n\nScope:    %s\nState:    %s\nFrom:     project %s, run %s, node %s, working for %s\nDigest:   %s\n%s\n%s\n",
		l.GetTitle(), l.GetScope(), l.GetState(), l.GetProject(), l.GetRunId(), l.GetNodeKey(), l.GetProposedBy(), l.GetDigest(),
		decided, indent(l.GetBody(), "    "))
	return err
}

func newLessonDecideCmd(approve bool) *cobra.Command {
	var comment string
	cmd := &cobra.Command{
		Use:   "approve <id>",
		Short: "Approve a lesson: the lessons sources of its scope serve it to agents",
		Long: `Approve makes a lesson searchable through the KnowledgeSources with
connector "lessons" at the lesson's scope. You must be allowed to apply
resources at that scope; a lesson shared beyond its project must be
approved by someone other than the person the agent worked for.`,
		Args: cobra.ExactArgs(1),
	}
	if !approve {
		cmd.Use, cmd.Short = "reject <id>", "Reject a pending lesson, or withdraw an approved one"
		cmd.Long = "Reject keeps a pending lesson out of shared knowledge, or withdraws an approved one: the\nlessons sources of its scope drop it at their next sync, which starts right away."
	}
	newClients := serverFlag(cmd)
	cmd.Flags().StringVar(&comment, "comment", "", "why, recorded with the decision")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		c, err := newClients()
		if err != nil {
			return err
		}
		var l *bloomeryv1.Lesson
		if approve {
			resp, err := c.knowledge.ApproveLesson(cmd.Context(), connect.NewRequest(&bloomeryv1.ApproveLessonRequest{Id: args[0], Comment: comment}))
			if err != nil {
				return rpcError("approve lesson", err)
			}
			l = resp.Msg.GetLesson()
		} else {
			resp, err := c.knowledge.RejectLesson(cmd.Context(), connect.NewRequest(&bloomeryv1.RejectLessonRequest{Id: args[0], Comment: comment}))
			if err != nil {
				return rpcError("reject lesson", err)
			}
			l = resp.Msg.GetLesson()
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "Lesson %s (%s) %s by %s.\n", l.GetId(), l.GetScope(), l.GetState(), l.GetDecidedBy())
		return err
	}
	return cmd
}
