package scm_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
)

func TestCommitStatusValidate(t *testing.T) {
	ok := scm.CommitStatus{SHA: strings.Repeat("a", 40), Name: "bloomery/evidence", State: scm.StatusSuccess,
		Title: "Evidence verified", DetailsURL: "https://bloomery.example.com/runs/1?tab=evidence"}
	require.NoError(t, ok.Validate())
	noLink := ok
	noLink.DetailsURL = ""
	require.NoError(t, noLink.Validate(), "a status without a link is fine")
	full := ok
	full.Title, full.Summary = strings.Repeat("é", scm.MaxStatusTitle), strings.Repeat("x", scm.MaxStatusSummary)
	require.NoError(t, full.Validate(), "limits count characters, not bytes")

	for name, change := range map[string]func(*scm.CommitStatus){
		"no sha":       func(s *scm.CommitStatus) { s.SHA = "" },
		"no name":      func(s *scm.CommitStatus) { s.Name = "" },
		"long name":    func(s *scm.CommitStatus) { s.Name = strings.Repeat("n", scm.MaxStatusName+1) },
		"pending":      func(s *scm.CommitStatus) { s.State = "pending" },
		"no title":     func(s *scm.CommitStatus) { s.Title = "" },
		"long title":   func(s *scm.CommitStatus) { s.Title = strings.Repeat("t", scm.MaxStatusTitle+1) },
		"long summary": func(s *scm.CommitStatus) { s.Summary = strings.Repeat("s", scm.MaxStatusSummary+1) },
		"long details url": func(s *scm.CommitStatus) {
			s.DetailsURL = "https://x.example.com/" + strings.Repeat("p", scm.MaxStatusDetailsURL)
		},
		"relative url":   func(s *scm.CommitStatus) { s.DetailsURL = "/runs/1" },
		"javascript url": func(s *scm.CommitStatus) { s.DetailsURL = "javascript:alert(1)" },
	} {
		t.Run(name, func(t *testing.T) {
			bad := ok
			change(&bad)
			require.Error(t, bad.Validate())
		})
	}
}

func TestTokenGitUsername(t *testing.T) {
	require.Equal(t, "oauth2", scm.Token{Value: "t"}.GitUsername(), "no user named: oauth2")
	require.Equal(t, "x-token-auth", scm.Token{Value: "t", GitUser: "x-token-auth"}.GitUsername())
}
