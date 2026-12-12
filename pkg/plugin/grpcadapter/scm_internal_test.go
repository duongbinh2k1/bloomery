package grpcadapter

import (
	"testing"

	"github.com/stretchr/testify/require"

	pb "github.com/duongbinh2k1/bloomery/gen/go/bloomery/plugin/v1alpha1"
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
