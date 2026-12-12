//go:build integration

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const scheduleFixtures = `
apiVersion: bloomery.dev/v1alpha1
kind: Project
metadata: {name: nightly, scope: unit/dev-center}
spec:
  repo: {provider: local, url: ./nightly}
  members: [__MEMBERS__]
  schedules:
    weekly-deps: {workflow: hold, cron: "0 6 * * 1", timezone: Europe/Berlin, inputs: {}}
---
apiVersion: bloomery.dev/v1alpha1
kind: Workflow
metadata: {name: hold, scope: project/nightly}
spec:
  start: wait
  nodes:
    wait: {type: wait, signal: go}
`

// ADR 0036: applying schedules needs a member, who owns the runs; the
// CLI lists them with their next slot.
func TestScheduleCLI(t *testing.T) {
	server, users := startServerWithUsers(t)
	r := runner{t: t, server: server, users: users}
	r.must("admin", "apply", "-f", "../../examples/getting-started.yaml")
	file := filepath.Join(t.TempDir(), "nightly.yaml")
	write := func(members string) {
		require.NoError(t, os.WriteFile(file, []byte(strings.ReplaceAll(scheduleFixtures, "__MEMBERS__", members)), 0o600))
	}

	write("alice")
	out, err := r.as("admin", "apply", "-f", file)
	require.Error(t, err)
	require.Contains(t, out+err.Error(), "admin is not a member")

	write("alice, admin")
	r.must("admin", "apply", "-f", file)
	out = r.must("alice", "schedule", "list", "--project", "nightly")
	require.Contains(t, out, "weekly-deps")
	require.Contains(t, out, "0 6 * * 1 (Europe/Berlin)")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	require.Len(t, lines, 2)
	fields := strings.Fields(lines[1])
	require.Equal(t, []string{"weekly-deps", "hold"}, fields[:2])
	require.Contains(t, lines[1], " admin ", "the owner is who applied the project")
	require.Regexp(t, `T0[45]:00:00Z +-$`, lines[1], "next is a Monday 06:00 in Berlin; nothing fired yet")

	_, err = r.as("bob", "schedule", "list", "--project", "nightly")
	require.ErrorContains(t, err, "permission_denied")
}
