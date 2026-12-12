package main

import (
	"fmt"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/pkg/bundle"
)

func newCheckRulesCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "check-rules", Short: "Publish the rule files a pack's checks read (ADR 0050)", Args: cobra.NoArgs}
	cmd.AddCommand(newCheckRulesPushCmd())
	return cmd
}

func newCheckRulesPushCmd() *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "push <dir>",
		Short: "Upload a directory of check rules and print its digest",
		Long: `Push packs a directory of rule files (lint configuration, architecture
rules, thresholds) into a canonical bundle (hidden files skipped, symlinks
rejected) and uploads it. Put the printed digest in the Pack's
spec.checkRules.digest and apply the Pack: runs of projects using it mount
the files read-only at /bloomery/check-rules/<pack>, named by
$BLOOMERY_CHECK_RULES, where the project's verify commands read them.
The server refuses bundles that look like they contain secrets.`,
		Args: cobra.ExactArgs(1),
	}
	newClients := serverFlag(cmd)
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "build the bundle and print its digest without uploading it")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		files, err := bundle.FromDir(args[0])
		if err != nil {
			return fmt.Errorf("check rules: %w", err)
		}
		b, err := bundle.New(files)
		if err != nil {
			return fmt.Errorf("check rules: %w", err)
		}
		if !dryRun {
			c, err := newClients()
			if err != nil {
				return err
			}
			pushed, err := c.resources.PushCheckRules(cmd.Context(), connect.NewRequest(&bloomeryv1.PushCheckRulesRequest{Bundle: b.Tar}))
			if err != nil {
				return rpcError("push check rules", err)
			}
			if pushed.Msg.GetDigest() != b.Digest {
				return fmt.Errorf("push check rules: the server stored %s, want %s", pushed.Msg.GetDigest(), b.Digest)
			}
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s (%d files)\n\nIn the Pack:\n  spec:\n    checkRules:\n      digest: %s\n", b.Digest, len(b.Files), b.Digest)
		return err
	}
	return cmd
}
