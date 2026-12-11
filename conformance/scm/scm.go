// Package scm is the conformance suite for scm.Provider (DESIGN §23.4).
package scm

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
)

// Fixture is a repository prepared for the suite: branch "main" at MainSHA
// and branch "feature" at FeatureSHA, one commit ahead of main.
type Fixture struct {
	Repo       scm.RepoRef
	MainSHA    string
	FeatureSHA string
	// Issue is the number of an existing issue, or "" for a provider
	// without issues.
	Issue string
}

// Run checks p against the provider contract.
func Run(t *testing.T, p scm.Provider, fx Fixture) {
	t.Helper()
	ctx := t.Context()
	require.NotEmpty(t, p.Info().Name)

	head, err := p.GetBranchHead(ctx, fx.Repo, "main")
	require.NoError(t, err)
	require.Equal(t, fx.MainSHA, head)
	head, err = p.GetBranchHead(ctx, fx.Repo, "feature")
	require.NoError(t, err)
	require.Equal(t, fx.FeatureSHA, head)
	_, err = p.GetBranchHead(ctx, fx.Repo, "no-such-branch")
	require.ErrorIs(t, err, scm.ErrBranchNotFound)

	_, err = p.IssueToken(ctx, fx.Repo, scm.TokenScope{PushPrefix: "bloomery/run-1"})
	require.NoError(t, err)

	req := scm.MRRequest{
		Repo: fx.Repo, SourceBranch: "feature", TargetBranch: "main",
		Title: "Conformance", Description: "body", IdempotencyKey: "conformance-1",
	}
	mr, err := p.OpenMergeRequest(ctx, req)
	require.NoError(t, err)
	require.NotEmpty(t, mr.ID)
	require.Equal(t, fx.FeatureSHA, mr.SourceSHA)
	again, err := p.OpenMergeRequest(ctx, req)
	require.NoError(t, err)
	require.Equal(t, mr.ID, again.ID, "the same idempotency key returns the same merge request")

	missing := req
	missing.SourceBranch, missing.IdempotencyKey = "no-such-branch", "conformance-2"
	_, err = p.OpenMergeRequest(ctx, missing)
	require.ErrorIs(t, err, scm.ErrBranchNotFound)

	require.NoError(t, p.CommentMergeRequest(ctx, scm.MRRef{Repo: fx.Repo, ID: mr.ID}, "verified"))
	require.ErrorIs(t, p.CommentMergeRequest(ctx, scm.MRRef{Repo: fx.Repo, ID: "999999"}, "x"), scm.ErrNotFound)

	if fx.Issue == "" {
		require.ErrorIs(t, p.CommentIssue(ctx, fx.Repo, "1", "x"), scm.ErrNotSupported)
		return
	}
	require.NoError(t, p.CommentIssue(ctx, fx.Repo, fx.Issue, "Run started"))
	require.ErrorIs(t, p.CommentIssue(ctx, fx.Repo, "999999", "x"), scm.ErrNotFound)
	require.ErrorIs(t, p.CommentIssue(ctx, fx.Repo, "../1", "x"), scm.ErrNotFound)
}
