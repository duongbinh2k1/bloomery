package resource

import (
	"testing"

	"github.com/stretchr/testify/require"

	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

func TestCheckSchedules(t *testing.T) {
	require.Empty(t, checkSchedules(map[string]api.Schedule{
		"weekly-deps": {Workflow: "upgrade-deps", Cron: "0 6 * * 1", Timezone: "Europe/Berlin"},
		"nightly":     {Workflow: "docs", Cron: "@daily"},
	}))
	got := checkSchedules(map[string]api.Schedule{
		"Bad_Name": {Workflow: "w", Cron: "@daily"},
		"no-wf":    {Cron: "@daily"},
		"every":    {Workflow: "w", Cron: "@every 5m"},
		"zone":     {Workflow: "w", Cron: "@daily", Timezone: "Mars/Base"},
	})
	paths := map[string]string{}
	for _, p := range got {
		paths[p.Path] = p.Message
	}
	require.Len(t, paths, 4)
	require.Contains(t, paths, "spec.schedules.Bad_Name")
	require.Equal(t, "is required", paths["spec.schedules.no-wf.workflow"])
	require.Contains(t, paths["spec.schedules.every.cron"], "@every is not supported")
	require.Contains(t, paths["spec.schedules.zone.timezone"], "unknown time zone")
}
