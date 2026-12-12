package eventswebhook

import (
	"testing"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/stretchr/testify/require"
)

func TestNewRejectsBadConfig(t *testing.T) {
	t.Setenv("WH_SECRET", "x")
	for name, c := range map[string]Config{
		"no url":      {SecretEnv: "WH_SECRET"},
		"not http":    {URL: "ftp://h", SecretEnv: "WH_SECRET"},
		"no secret":   {URL: "http://h"},
		"unset env":   {URL: "http://h", SecretEnv: "WH_SECRET_UNSET"},
		"bad timeout": {URL: "http://h", SecretEnv: "WH_SECRET", Timeout: "x"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := New(t.Context(), c, plugin.Host{})
			require.Error(t, err)
		})
	}
}
