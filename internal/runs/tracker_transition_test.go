package runs

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/engine"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

func TestNextTransition(t *testing.T) {
	all := api.TrackerTransitions{Started: "In Progress", Review: "In Review", Succeeded: "Done", Failed: "Rejected"}
	for _, tc := range []struct {
		name          string
		tr            api.TrackerTransitions
		shown         string
		status        engine.RunStatus
		mrs           int
		stage, target string
	}{
		{"a new run starts", all, "", engine.RunRunning, 0, stageStarted, "In Progress"},
		{"a pending run is started too", all, "", engine.RunPending, 0, stageStarted, "In Progress"},
		{"started is shown once", all, stageStarted, engine.RunRunning, 0, stageStarted, ""},
		{"a merge request means review", all, stageStarted, engine.RunRunning, 1, stageReview, "In Review"},
		{"review is shown once", all, stageReview, engine.RunRunning, 2, stageReview, ""},
		{"success", all, stageReview, engine.RunSucceeded, 1, stageSucceeded, "Done"},
		{"success skips stages it never showed", all, "", engine.RunSucceeded, 1, stageSucceeded, "Done"},
		{"failure", all, stageStarted, engine.RunFailed, 0, stageFailed, "Rejected"},
		{"cancellation is a failure", all, stageStarted, engine.RunCanceled, 0, stageFailed, "Rejected"},
		{"an ended ticket never moves back", all, stageSucceeded, engine.RunRunning, 0, stageSucceeded, ""},
		{"review never moves back to started", all, stageReview, engine.RunRunning, 0, stageReview, ""},
		{"a stage without a status advances without moving", api.TrackerTransitions{Succeeded: "Done"}, "", engine.RunRunning, 0, stageStarted, ""},
		{"no transitions at all", api.TrackerTransitions{}, stageStarted, engine.RunFailed, 0, stageFailed, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stage, target := nextTransition(tc.tr, tc.shown, tc.status, tc.mrs)
			require.Equal(t, tc.stage, stage)
			require.Equal(t, tc.target, target)
		})
	}
}

func TestTransitionsJSON(t *testing.T) {
	raw, err := transitionsJSON(nil)
	require.NoError(t, err)
	require.JSONEq(t, `{}`, string(raw), "a project without a tracker freezes no transitions")
	raw, err = transitionsJSON(&api.ProjectTracker{Provider: "jira", Project: "BILL",
		Transitions: &api.TrackerTransitions{Started: "In Progress", Succeeded: "Done"}})
	require.NoError(t, err)
	require.JSONEq(t, `{"started":"In Progress","succeeded":"Done"}`, string(raw))
}
