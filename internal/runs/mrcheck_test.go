package runs

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/evidence"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
)

func validReport() evidence.Report {
	return evidence.Report{Valid: true, RunID: "r1", Entries: []evidence.EntryReport{{Kind: evidence.KindRun, Valid: true}}}
}

// ADR 0060: a run that failed, or whose evidence does not verify, fails
// the status.
func TestEvidenceStatusState(t *testing.T) {
	mr := db.MergeRequest{SourceSha: "abc", SourceBranch: "b", RunID: mustUUID("00000000-0000-0000-0000-000000000001")}
	ok := EvidenceStatus(validReport(), "succeeded", mr, "")
	require.Equal(t, scm.StatusSuccess, ok.State)
	require.NoError(t, ok.Validate())
	failed := EvidenceStatus(validReport(), "failed", mr, "")
	require.Equal(t, scm.StatusFailure, failed.State)
	require.Equal(t, "Evidence verified; run failed", failed.Title)
	bad := validReport()
	bad.Valid = false
	invalid := EvidenceStatus(bad, "succeeded", mr, "")
	require.Equal(t, scm.StatusFailure, invalid.State)
	require.Equal(t, "Evidence did not verify; run succeeded", invalid.Title)
}

// The summary is cut to what a check run holds.
func TestEvidenceStatusSummaryFits(t *testing.T) {
	rep := evidence.Report{RunID: "r1"}
	for range 3000 {
		rep.Errors = append(rep.Errors, strings.Repeat("e", 40))
	}
	st := EvidenceStatus(rep, "failed", db.MergeRequest{SourceSha: "abc"}, "")
	require.NoError(t, st.Validate())
	require.True(t, strings.HasSuffix(st.Summary, "…"))
}

func TestCheckRetryDelay(t *testing.T) {
	require.Equal(t, 10*time.Second, CheckRetryDelay(1))
	require.Equal(t, 20*time.Second, CheckRetryDelay(2))
	require.Equal(t, 320*time.Second, CheckRetryDelay(6))
	require.Equal(t, 2560*time.Second, CheckRetryDelay(9))
	require.Equal(t, time.Hour, CheckRetryDelay(10))
	require.Equal(t, time.Hour, CheckRetryDelay(maxCheckAttempts))
	var total time.Duration
	for i := 1; i < maxCheckAttempts; i++ {
		total += CheckRetryDelay(i)
	}
	require.Less(t, total, 4*time.Hour, "the server gives up within hours")
}
