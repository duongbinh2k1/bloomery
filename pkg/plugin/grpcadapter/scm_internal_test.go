package grpcadapter

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/duongbinh2k1/bloomery/gen/go/bloomery/plugin/v1alpha1"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
)

// ADR 0056: hosts and plugins built before added_labels still understand
// each other through the single label field.
func TestIssueLabelsAcrossVersions(t *testing.T) {
	old := &pb.IssueEvent{Kind: scm.IssueLabeled, Sender: "alice", Number: "3", Label: "bloomery"}
	require.Equal(t, []string{"bloomery"}, issueFrom(old).AddedLabels, "a plugin that only sets label")
	both := &pb.IssueEvent{Kind: scm.IssueLabeled, Label: "bloomery", AddedLabels: []string{"bloomery", "ui"}}
	require.Equal(t, []string{"bloomery", "ui"}, issueFrom(both).AddedLabels, "added_labels wins")
	require.Nil(t, issueFrom(&pb.IssueEvent{Kind: scm.IssueCommented, Comment: "hi"}).AddedLabels)

	require.Equal(t, "bloomery", issueTo(&scm.IssueEvent{AddedLabels: []string{"bloomery"}}).GetLabel(), "an older host reads one label")
	require.Empty(t, issueTo(&scm.IssueEvent{AddedLabels: []string{"bloomery", "ui"}}).GetLabel(),
		"several labels cannot be told to an older host as one")
}

// oldSCMPlugin is a plugin built before ADR 0060: it has no SetCommitStatus.
type oldSCMPlugin struct {
	pb.SCMProviderClient
	err error
}

func (o oldSCMPlugin) SetCommitStatus(context.Context, *pb.SetCommitStatusRequest, ...grpc.CallOption) (*pb.Empty, error) {
	return nil, o.err
}

// ADR 0060: a plugin without SetCommitStatus is a provider without commit
// statuses; other Unimplemented answers and errors are not mistaken for it.
func TestCommitStatusFromOlderPlugins(t *testing.T) {
	st := scm.CommitStatus{SHA: "a", Name: "bloomery/evidence", State: scm.StatusSuccess, Title: "ok"}
	old := &scmClient{c: oldSCMPlugin{err: status.Error(codes.Unimplemented, "method SetCommitStatus not implemented")}}
	require.ErrorIs(t, old.SetCommitStatus(t.Context(), scm.RepoRef{}, st), scm.ErrNotSupported)
	failing := &scmClient{c: oldSCMPlugin{err: status.Error(codes.Unavailable, "connection refused")}}
	err := failing.SetCommitStatus(t.Context(), scm.RepoRef{}, st)
	require.Error(t, err)
	require.NotErrorIs(t, err, scm.ErrNotSupported)
	sandboxUnsupported := &scmClient{c: oldSCMPlugin{err: toStatus(sandbox.ErrNotSupported)}}
	require.NotErrorIs(t, sandboxUnsupported.SetCommitStatus(t.Context(), scm.RepoRef{}, st), scm.ErrNotSupported,
		"a sentinel with a reason keeps its own meaning")
}
