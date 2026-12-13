package gatewaylitellm

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/gateway"
	"github.com/duongbinh2k1/bloomery/plugins/gateway-litellm/litellmtest"
)

func TestNewRejectsBadConfig(t *testing.T) {
	t.Setenv("LLM_KEY", "m")
	for name, c := range map[string]Config{
		"no url":       {MasterKeyEnv: "LLM_KEY"},
		"not http":     {URL: "ftp://x", MasterKeyEnv: "LLM_KEY"},
		"missing env":  {URL: "http://x", MasterKeyEnv: "LLM_KEY_UNSET"},
		"bad timeout":  {URL: "http://x", MasterKeyEnv: "LLM_KEY", Timeout: "soon"},
		"zero timeout": {URL: "http://x", MasterKeyEnv: "LLM_KEY", Timeout: "0s"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := New(t.Context(), c, plugin.Host{})
			require.Error(t, err)
		})
	}
}

func TestIssueKeySendsBudgetAndModels(t *testing.T) {
	f := litellmtest.New("m")
	t.Cleanup(f.Close)
	t.Setenv("LLM_KEY", "m")
	g, err := New(t.Context(), Config{URL: f.URL, PublicURL: "http://gateway.internal:4000/", MasterKeyEnv: "LLM_KEY"}, plugin.Host{})
	require.NoError(t, err)
	k, err := g.IssueKey(t.Context(), gateway.KeyRequest{TaskID: "t", RunID: "r", MaxBudgetUSD: 0.75,
		Models: []string{"m1"}, TTL: 90 * time.Second})
	require.NoError(t, err)
	require.Equal(t, "http://gateway.internal:4000", k.BaseURL)
	keys := f.Keys()
	require.Len(t, keys, 1)
	require.InDelta(t, 0.75, *keys[0].MaxBudget, 1e-9)
	require.Equal(t, []string{"m1"}, keys[0].Models)
	require.Equal(t, "90s", keys[0].Duration)
	require.Equal(t, map[string]string{"bloomery_task_id": "t", "bloomery_run_id": "r"}, keys[0].Metadata)

	_, err = g.IssueKey(t.Context(), gateway.KeyRequest{TaskID: "t2"})
	require.NoError(t, err)
	uncapped := 0
	for _, k := range f.Keys() {
		if k.MaxBudget == nil {
			uncapped++
		}
	}
	require.Equal(t, 1, uncapped, "no budget means no max_budget")
}

// A key for one model names the providers LiteLLM routes it to (ADR 0049).
func TestIssueKeyReportsProviders(t *testing.T) {
	f := litellmtest.New("m")
	t.Cleanup(f.Close)
	f.Providers = map[string][]string{"claude": {"bedrock", "anthropic", "bedrock"}}
	t.Setenv("LLM_KEY", "m")
	g, err := New(t.Context(), Config{URL: f.URL, MasterKeyEnv: "LLM_KEY"}, plugin.Host{})
	require.NoError(t, err)
	k, err := g.IssueKey(t.Context(), gateway.KeyRequest{TaskID: "t", Models: []string{"claude"}})
	require.NoError(t, err)
	require.Equal(t, []string{"anthropic", "bedrock"}, k.Providers, "sorted, without duplicates")

	k, err = g.IssueKey(t.Context(), gateway.KeyRequest{TaskID: "t", Models: []string{"unknown"}})
	require.NoError(t, err)
	require.Empty(t, k.Providers, "a model group LiteLLM does not know has no provider")

	f.FailNext = 1
	_, err = g.IssueKey(t.Context(), gateway.KeyRequest{TaskID: "t", Models: []string{"claude"}})
	require.ErrorContains(t, err, "model group info", "a failed lookup fails the key: the evidence is not silently incomplete")
	require.Len(t, f.Keys(), 2, "no key is issued when the lookup fails")
}

func TestErrorsAreReported(t *testing.T) {
	f := litellmtest.New("m")
	t.Cleanup(f.Close)
	t.Setenv("LLM_KEY", "wrong")
	g, err := New(t.Context(), Config{URL: f.URL, MasterKeyEnv: "LLM_KEY"}, plugin.Host{})
	require.NoError(t, err)
	_, err = g.IssueKey(t.Context(), gateway.KeyRequest{TaskID: "t"})
	require.ErrorContains(t, err, "HTTP 401")
	require.NotContains(t, err.Error(), "wrong", "the master key is not echoed")

	t.Setenv("LLM_KEY", "m")
	g, err = New(t.Context(), Config{URL: f.URL, MasterKeyEnv: "LLM_KEY"}, plugin.Host{})
	require.NoError(t, err)
	f.FailNext = 1
	_, err = g.Usage(t.Context(), "x")
	require.ErrorContains(t, err, "HTTP 500")
	f.FailNext = 1
	require.ErrorContains(t, g.RevokeKey(t.Context(), "x"), "HTTP 500")
}

// TestUsageCountsSpendRecordedAfterRevoke is the race of ADR 0066: LiteLLM
// records spend in batches, so spend can land after the key is deleted.
func TestUsageCountsSpendRecordedAfterRevoke(t *testing.T) {
	f := litellmtest.New("m")
	t.Cleanup(f.Close)
	t.Setenv("LLM_KEY", "m")
	g, err := New(t.Context(), Config{URL: f.URL, MasterKeyEnv: "LLM_KEY"}, plugin.Host{})
	require.NoError(t, err)
	k, err := g.IssueKey(t.Context(), gateway.KeyRequest{TaskID: "t"})
	require.NoError(t, err)
	require.True(t, f.AddSpend(k.Value, 0.25))
	f.HoldSpend = true
	require.True(t, f.AddSpend(k.Value, 0.5))

	u, err := g.Usage(t.Context(), k.ID)
	require.NoError(t, err)
	require.InDelta(t, 0.25, u.SpendUSD, 1e-9, "held spend is not recorded yet")
	require.NoError(t, g.RevokeKey(t.Context(), k.ID))
	f.Flush()

	u, err = g.Usage(t.Context(), k.ID)
	require.NoError(t, err)
	require.InDelta(t, 0.75, u.SpendUSD, 1e-9, "spend recorded after the delete counts")
	require.Equal(t, int64(20), u.InputTokens)
	require.Equal(t, int64(10), u.OutputTokens)
}

func TestUsageDelay(t *testing.T) {
	f := litellmtest.New("m")
	t.Cleanup(f.Close)
	t.Setenv("LLM_KEY", "m")
	g, err := New(t.Context(), Config{URL: f.URL, MasterKeyEnv: "LLM_KEY"}, plugin.Host{})
	require.NoError(t, err)
	require.Equal(t, DefaultUsageDelay, g.Info().UsageDelay)
	g, err = New(t.Context(), Config{URL: f.URL, MasterKeyEnv: "LLM_KEY", UsageDelay: "5m"}, plugin.Host{})
	require.NoError(t, err)
	require.Equal(t, 5*time.Minute, g.Info().UsageDelay)
	for _, bad := range []string{"soon", "-1s"} {
		_, err = New(t.Context(), Config{URL: f.URL, MasterKeyEnv: "LLM_KEY", UsageDelay: bad}, plugin.Host{})
		require.ErrorContains(t, err, "usageDelay", bad)
	}
}
