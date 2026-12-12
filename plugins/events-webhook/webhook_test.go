package eventswebhook

import (
	"testing"
	"time"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/stretchr/testify/require"
)

func TestSignAndVerify(t *testing.T) {
	secret, body := []byte("k"), []byte(`{"a":1}`)
	now := time.Unix(1_700_000_000, 0)
	h := Sign(secret, now, body)
	require.Regexp(t, `^t=1700000000,v1=[0-9a-f]{64}$`, h)
	require.NoError(t, Verify(secret, h, body, now.Add(4*time.Minute)))
	require.NoError(t, Verify(secret, "v1=00,"+h, body, now), "any matching v1 is accepted (secret rotation)")

	for name, c := range map[string]struct {
		secret []byte
		header string
		body   []byte
		at     time.Time
	}{
		"other secret":    {[]byte("x"), h, body, now},
		"changed body":    {secret, h, []byte(`{"a":2}`), now},
		"too old":         {secret, h, body, now.Add(6 * time.Minute)},
		"from the future": {secret, h, body, now.Add(-6 * time.Minute)},
		"no timestamp":    {secret, "v1=abc", body, now},
		"no signature":    {secret, "t=1700000000", body, now},
		"garbage":         {secret, "nonsense", body, now},
	} {
		t.Run(name, func(t *testing.T) {
			require.ErrorIs(t, Verify(c.secret, c.header, c.body, c.at), ErrBadSignature)
		})
	}
}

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
