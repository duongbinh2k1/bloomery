package main

import (
	"bytes"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
)

func TestReportTime(t *testing.T) {
	ts, err := reportTime("since", "2026-07-01")
	require.NoError(t, err)
	require.Equal(t, time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC), ts.AsTime())
	ts, err = reportTime("until", "2026-07-01T10:00:00+07:00")
	require.NoError(t, err)
	require.Equal(t, time.Date(2026, 7, 1, 3, 0, 0, 0, time.UTC), ts.AsTime())
	ts, err = reportTime("since", "")
	require.NoError(t, err)
	require.Nil(t, ts, "empty is unbounded")
	_, err = reportTime("since", "July")
	require.ErrorContains(t, err, "--since")
}

// One CSV row per item and approval, so a register can filter by approver.
func TestInventoryCSV(t *testing.T) {
	at := timestamppb.New(time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC))
	items := []*bloomeryv1.InventoryItem{
		{Project: "p", Kind: "model", Name: "claude", Providers: []string{"anthropic", "bedrock"}, Tasks: 2, Runs: 1, FirstUsed: at, LastUsed: at},
		{Project: "p", Kind: "skill", Name: "api", Version: "sha256:s1", Source: "oci://reg.example/skills/api:1", Tasks: 2, Runs: 1, FirstUsed: at, LastUsed: at,
			Approvals: []*bloomeryv1.InventoryApproval{{Scope: "org", ApprovedBy: "lea", ApprovedAt: at}, {Scope: "unit/dev", ApprovedBy: "lou", ApprovedAt: at}}},
	}
	var b bytes.Buffer
	require.NoError(t, inventoryCSV(&b, items))
	require.Equal(t, `project,kind,name,version,providers,tasks,runs,first_used,last_used,approval_scope,approved_by,approved_at,source
p,model,claude,,anthropic;bedrock,2,1,2026-11-02T09:00:00Z,2026-11-02T09:00:00Z,,,,
p,skill,api,sha256:s1,,2,1,2026-11-02T09:00:00Z,2026-11-02T09:00:00Z,org,lea,2026-11-02T09:00:00Z,oci://reg.example/skills/api:1
p,skill,api,sha256:s1,,2,1,2026-11-02T09:00:00Z,2026-11-02T09:00:00Z,unit/dev,lou,2026-11-02T09:00:00Z,oci://reg.example/skills/api:1
`, b.String())

	b.Reset()
	require.NoError(t, inventoryTable(&b, items))
	require.Contains(t, b.String(), "anthropic,bedrock")
	require.Contains(t, b.String(), "lea@org 2026-11-02, lou@unit/dev 2026-11-02")
}
