// Package scm is the conformance suite for scm.Provider (DESIGN §23.4).
package scm

import (
	"errors"
	"strings"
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
	// GitUser is the user name git must send with the provider's tokens
	// (scm.Token.GitUsername).
	GitUser string
	// RevocableTokens is true when the provider's tokens carry an ID for
	// RevokeToken (ADR 0070).
	RevocableTokens bool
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

	tok, err := p.IssueToken(ctx, fx.Repo, scm.TokenScope{PushPrefix: "bloomery/run-1"})
	require.NoError(t, err)
	require.Equal(t, fx.GitUser, tok.GitUsername(), "the user name git sends with the token")
	revokeToken(t, p, fx, tok)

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

	commitStatus(t, p, fx)

	if fx.Issue == "" {
		require.ErrorIs(t, p.CommentIssue(ctx, fx.Repo, "1", "x"), scm.ErrNotSupported)
		return
	}
	require.NoError(t, p.CommentIssue(ctx, fx.Repo, fx.Issue, "Run started"))
	require.ErrorIs(t, p.CommentIssue(ctx, fx.Repo, "999999", "x"), scm.ErrNotFound)
	require.ErrorIs(t, p.CommentIssue(ctx, fx.Repo, "../1", "x"), scm.ErrNotFound)
}

// revokeToken checks RevokeToken (ADR 0070): a token with an ID is revoked
// and revoking it again succeeds; a token without one needs nothing.
func revokeToken(t *testing.T, p scm.Provider, fx Fixture, tok scm.Token) {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, p.RevokeToken(ctx, fx.Repo, ""), "no id: nothing to revoke")
	if fx.RevocableTokens {
		require.NotEmpty(t, tok.ID, "the fixture's tokens can be revoked")
	}
	if tok.ID == "" {
		return
	}
	require.NotContains(t, tok.ID, tok.Value, "the id is stored and logged: it must not hold the token")
	require.NoError(t, p.RevokeToken(ctx, fx.Repo, tok.ID))
	require.NoError(t, p.RevokeToken(ctx, fx.Repo, tok.ID), "revoking a revoked token succeeds")
}

// commitStatus checks SetCommitStatus (ADR 0060): a provider without
// commit statuses says so; one with them accepts a status, a repeat that
// changes it, and refuses an invalid status or an unknown commit.
func commitStatus(t *testing.T, p scm.Provider, fx Fixture) {
	t.Helper()
	ctx := t.Context()
	st := scm.CommitStatus{SHA: fx.FeatureSHA, Ref: "feature", Name: scm.EvidenceStatusName, State: scm.StatusFailure,
		Title: "Run failed", Summary: "**Conformance**", DetailsURL: "https://bloomery.example.com/runs/c-1?tab=evidence",
		ExternalID: "c-1"}
	err := p.SetCommitStatus(ctx, fx.Repo, st)
	if errors.Is(err, scm.ErrNotSupported) {
		return
	}
	require.NoError(t, err)
	st.State, st.Title = scm.StatusSuccess, "Evidence verified"
	require.NoError(t, p.SetCommitStatus(ctx, fx.Repo, st), "a repeat replaces the status")
	noLink := st
	noLink.DetailsURL, noLink.Summary = "", ""
	require.NoError(t, p.SetCommitStatus(ctx, fx.Repo, noLink), "link and summary are optional")
	invalid := st
	invalid.State = "pending"
	require.Error(t, p.SetCommitStatus(ctx, fx.Repo, invalid))
	unknown := st
	unknown.SHA = strings.Repeat("0", 40)
	require.ErrorIs(t, p.SetCommitStatus(ctx, fx.Repo, unknown), scm.ErrNotFound)
}
