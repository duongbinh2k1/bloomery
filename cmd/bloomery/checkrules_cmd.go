package main

import (
	"fmt"
	"strings"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/pkg/bundle"
)

func newCheckRulesCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "check-rules", Short: "Publish the rule files a pack's checks read (ADR 0050)", Args: cobra.NoArgs}
	cmd.AddCommand(newBundlePushCmd(bundlePush{
		what:  "check rules",
		short: "Upload a directory of check rules and print its digest",
		long: `Push packs a directory of rule files (lint configuration, architecture
rules, thresholds) into a canonical bundle (hidden files skipped, symlinks
rejected) and uploads it. Put the printed digest in the Pack's
spec.checkRules.digest and apply the Pack: runs of projects using it mount
the files read-only at /bloomery/check-rules/<pack>, named by
$BLOOMERY_CHECK_RULES, where the project's verify commands read them.
The server refuses bundles that look like they contain secrets.`,
		snippet: "checkRules:\n      digest: <digest>\n",
	}))
	return cmd
}

func newHoldoutCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "holdout", Short: "Publish checks agents never see (ADR 0058)", Args: cobra.NoArgs}
	cmd.AddCommand(newBundlePushCmd(bundlePush{
		what:  "holdout",
		short: "Upload a directory of holdout checks and print its digest",
		long: `Push packs a directory of hidden checks (tests, scripts, data) into a
canonical bundle (hidden files skipped, symlinks rejected) and uploads it.
Put the printed digest in the Pack's spec.holdout.digest, with the command
that runs them in spec.holdout.run, and apply the Pack. After an agent task
of a project using it, the runner checks the commit in a fresh sandbox with
the files mounted read-only at /bloomery/holdout/<pack>, named by
$BLOOMERY_HOLDOUT; only whether the command passed is kept. Agents never
see the files or the output. The server refuses bundles that look like
they contain secrets.`,
		snippet: "holdout:\n      digest: <digest>\n      run: sh $BLOOMERY_HOLDOUT/run.sh   # your command\n",
	}))
	return cmd
}

// bundlePush describes a command that uploads a directory as a bundle
// pinned in a Pack (check rules, holdouts).
type bundlePush struct {
	what, short, long string
	// snippet is the Pack field to paste, with <digest> for the digest.
	snippet string
}

func newBundlePushCmd(p bundlePush) *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{Use: "push <dir>", Short: p.short, Long: p.long, Args: cobra.ExactArgs(1)}
	newClients := serverFlag(cmd)
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "build the bundle and print its digest without uploading it")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		files, err := bundle.FromDir(args[0])
		if err != nil {
			return fmt.Errorf("%s: %w", p.what, err)
		}
		b, err := bundle.New(files)
		if err != nil {
			return fmt.Errorf("%s: %w", p.what, err)
		}
		if !dryRun {
			c, err := newClients()
			if err != nil {
				return err
			}
			// Holdouts are kept with the check rules (ADR 0058).
			pushed, err := c.resources.PushCheckRules(cmd.Context(), connect.NewRequest(&bloomeryv1.PushCheckRulesRequest{Bundle: b.Tar}))
			if err != nil {
				return rpcError("push "+p.what, err)
			}
			if pushed.Msg.GetDigest() != b.Digest {
				return fmt.Errorf("push %s: the server stored %s, want %s", p.what, pushed.Msg.GetDigest(), b.Digest)
			}
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s (%d files)\n\nIn the Pack:\n  spec:\n    %s", b.Digest, len(b.Files), strings.ReplaceAll(p.snippet, "<digest>", b.Digest))
		return err
	}
	return cmd
}
