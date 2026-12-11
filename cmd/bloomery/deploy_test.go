package main

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/server"
)

// The compose profile's config files must stay loadable by the real
// parsers (unknown keys are errors there).
func TestComposeConfigsLoad(t *testing.T) {
	cfg, err := server.ResolveConfig("../../deploy/compose/server.yaml", func(k string) string {
		if k == server.EnvDatabaseURL {
			return "postgres://bloomery@postgres/bloomery"
		}
		return ""
	}, server.Overrides{})
	require.NoError(t, err)
	require.Equal(t, "s3", cfg.ArtifactStore.Plugin)
	require.Equal(t, "litellm", cfg.Gateway.Plugin)

	rc, err := loadRunnerConfig("../../deploy/compose/runner.yaml")
	require.NoError(t, err)
	require.Equal(t, "process", rc.Sandbox.Plugin)
}
