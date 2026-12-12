package webhooksig

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSignAndVerify(t *testing.T) {
	secret, body := []byte("k"), []byte(`{"a":1}`)
	now := time.Unix(1_700_000_000, 0)
	h := Sign(secret, now, body)
	require.Regexp(t, `^t=1700000000,v1=[0-9a-f]{64}$`, h)
	at, err := Verify(secret, h, body, now.Add(4*time.Minute))
	require.NoError(t, err)
	require.True(t, at.Equal(now), "the signed time is returned")
	_, err = Verify(secret, "v1=00,"+h, body, now)
	require.NoError(t, err, "any matching v1 is accepted (secret rotation)")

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
		"other time":      {secret, "t=1700000001,v1=" + h[len("t=1700000000,v1="):], body, now},
		"no timestamp":    {secret, "v1=abc", body, now},
		"no signature":    {secret, "t=1700000000", body, now},
		"garbage":         {secret, "nonsense", body, now},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Verify(c.secret, c.header, c.body, c.at)
			require.ErrorIs(t, err, ErrBadSignature)
		})
	}
}
