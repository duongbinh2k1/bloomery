package main

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/runs"
	"github.com/duongbinh2k1/bloomery/pkg/evidence"
)

// The server tells people which commands to run in comments it posts on
// merge requests and tickets; each must be a real command of this CLI.
func TestCommentsNameRealCommands(t *testing.T) {
	comment := runs.VerificationComment(evidence.Report{Valid: true, RunID: "r1"}, "succeeded")
	cmds := regexp.MustCompile("bloomery [a-z][a-z -]*").FindAllString(comment, -1)
	require.NotEmpty(t, cmds, comment)
	for _, c := range cmds {
		args := strings.Fields(strings.TrimPrefix(c, "bloomery "))
		found, rest, err := newRootCmd().Find(args)
		require.NoError(t, err, c)
		require.NotEqual(t, "bloomery", found.Name(), "%q names no command", c)
		for _, a := range rest {
			require.False(t, regexp.MustCompile(`^[a-z]+$`).MatchString(a) && found.HasSubCommands(),
				"%q: %q is not a subcommand of %s", c, a, found.CommandPath())
		}
	}
}
