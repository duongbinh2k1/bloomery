package server

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	_ "github.com/duongbinh2k1/bloomery/plugins/builtin"
)

func TestNewTrackerResolver(t *testing.T) {
	t.Setenv("T_JIRA_TOKEN", "x")
	t.Setenv("T_JIRA_SECRET", "y")
	jira := map[string]any{"url": "https://acme.atlassian.net", "tokenEnv": "T_JIRA_TOKEN", "webhookSecretEnv": "T_JIRA_SECRET"}

	_, err := NewTrackerResolver(t.Context(), plugin.Host{}, map[string]map[string]any{"jira": jira}, map[string]map[string]any{"jira": {}})
	require.ErrorContains(t, err, `"jira" is configured both as an SCM and as a tracker`)

	r, err := NewTrackerResolver(t.Context(), plugin.Host{}, map[string]map[string]any{"jira": jira}, map[string]map[string]any{"local": {}})
	require.NoError(t, err)
	p, err := r("jira")
	require.NoError(t, err)
	require.Equal(t, "jira", p.Info().Name)
	_, err = r("linear")
	require.ErrorContains(t, err, "not configured")
}

func TestKnowledgeConnectorNameLessonsIsReserved(t *testing.T) {
	_, err := NewKnowledgeConnectors(t.Context(), plugin.Host{}, map[string]PluginConfig{"lessons": {Plugin: "files"}})
	require.ErrorContains(t, err, "builtin connector of approved lessons")
}

func TestCIHookNameIsReserved(t *testing.T) {
	_, err := NewSCMResolver(t.Context(), nil, map[string]map[string]any{"ci": {}})
	require.ErrorContains(t, err, "generic CI webhook")
	_, err = NewTrackerResolver(t.Context(), plugin.Host{}, map[string]map[string]any{"ci": {}}, nil)
	require.ErrorContains(t, err, "generic CI webhook")
}
