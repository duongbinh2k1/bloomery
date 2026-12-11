package runs

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/evidence"
)

func TestVerificationComment(t *testing.T) {
	ok := evidence.Report{Valid: true, RunID: "r1", Entries: []evidence.EntryReport{
		{Kind: evidence.KindTask, Valid: true}, {Kind: evidence.KindTask, Valid: true},
		{Kind: evidence.KindNode, Valid: true}, {Kind: evidence.KindRun, Valid: true}}}
	got := VerificationComment(ok, "succeeded")
	require.Contains(t, got, "✅ **Bloomery evidence verified** for run `r1` (outcome: succeeded)")
	require.Contains(t, got, "4 attestations: 2 task, 1 node, 1 run.")
	require.Contains(t, got, "bloomery evidence verify bundle.json")

	bad := evidence.Report{RunID: "r1", Errors: []string{"bundle: no run attestation"}, Entries: []evidence.EntryReport{
		{Index: 3, Kind: evidence.KindTask, ID: "t9", Errors: []string{"signature does not verify"}}}}
	got = VerificationComment(bad, "failed")
	require.Contains(t, got, "❌ **Bloomery evidence did not verify**")
	require.Contains(t, got, "- bundle: no run attestation")
	require.Contains(t, got, "- attestations[3] (task t9): signature does not verify")
}
