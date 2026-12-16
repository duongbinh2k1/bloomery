package runner

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestProtectedReviewDoesNotFailTheRounds(t *testing.T) {
	x, sb, _ := newExec(t, agentSpec(t, `{"enabled":false,"protectedPaths":["tests/**"],"onProtectedChange":"review","reviewRoles":["SA"]}`))
	put(t, sb, map[string]string{".bloomery/mock.yaml": mockScript})
	x.changed = func(context.Context) ([]string, error) {
		return []string{"ok.txt", "tests/test_a.py", lessonsPath}, nil
	}
	_, err := x.work(t.Context(), sb)
	require.NoError(t, err, "under review a hit does not fail the agent's rounds")

	hits, err := x.reviewHits(t.Context())
	require.NoError(t, err)
	require.Equal(t, []string{"tests/test_a.py"}, hits)
}

func TestReviewHitsOnlyUnderReview(t *testing.T) {
	for name, verify := range map[string]string{
		"fail mode":         `{"protectedPaths":["tests/**"],"onProtectedChange":"fail"}`,
		"review, no globs":  `{"protectedPaths":[],"onProtectedChange":"review","reviewRoles":["SA"]}`,
		"no verify section": `null`,
	} {
		t.Run(name, func(t *testing.T) {
			spec := agentSpec(t, verify)
			x, _, _ := newExec(t, spec)
			x.changed = func(context.Context) ([]string, error) { return []string{"tests/test_a.py"}, nil }
			hits, err := x.reviewHits(t.Context())
			require.NoError(t, err)
			require.Empty(t, hits)
		})
	}

	x, _, _ := newExec(t, agentSpec(t, `{"protectedPaths":["tests/**"],"onProtectedChange":"review","reviewRoles":["SA"]}`))
	x.spec.Kind = kindScript
	x.changed = func(context.Context) ([]string, error) { return []string{"tests/test_a.py"}, nil }
	hits, err := x.reviewHits(t.Context())
	require.NoError(t, err)
	require.Empty(t, hits, "script tasks run the workflow's commands, not an agent's")
}

func TestProtectedChangesInResult(t *testing.T) {
	x, _, _ := newExec(t, agentSpec(t, `{"protectedPaths":["tests/**"],"onProtectedChange":"review","reviewRoles":["SA"]}`))
	res := x.result(outcome{protected: []string{"tests/test_a.py"}}, nil)
	require.Equal(t, []string{"tests/test_a.py"}, res.GetProtectedChanges())

	res = x.result(outcome{protected: []string{"tests/test_a.py"}}, fail("verify_failed", "no"))
	require.Empty(t, res.GetProtectedChanges(), "a failed task asks for no review")
}

func TestProtectedIgnoresWhatIsNeverCommitted(t *testing.T) {
	// A policy protecting **/*.md must not hit the instructions file the
	// harness writes in its state dir, nor the runner's own files: none of
	// them is staged, so none is part of the agent's change.
	x, _, _ := newExec(t, agentSpec(t, `{"protectedPaths":["**/*.md","**/*.json"],"onProtectedChange":"review","reviewRoles":["SA"]}`))
	x.changed = func(context.Context) ([]string, error) {
		return []string{
			".bloomery/harness/CLAUDE.md", ".bloomery/harness/home/.codex/AGENTS.md",
			knowledgePath, lessonsPath, outputsPath,
			"README.md", ".bloomery/harness.md", "docs/a.json",
		}, nil
	}
	hits, err := x.reviewHits(t.Context())
	require.NoError(t, err)
	require.Equal(t, []string{"README.md", ".bloomery/harness.md", "docs/a.json"}, hits)
}

func TestUncommittedMatchesStageExcludes(t *testing.T) {
	cmds := stageCmds()
	for _, p := range uncommittedPaths {
		require.Contains(t, cmds[len(cmds)-1], p, "staging puts it back")
		require.True(t, uncommitted(p))
		require.True(t, uncommitted(p+"/x"))
	}
	require.False(t, uncommitted(".bloomery/harnessx/CLAUDE.md"), "a prefix is a whole path segment")
	require.False(t, uncommitted("src/.bloomery/harness/CLAUDE.md"))
}
