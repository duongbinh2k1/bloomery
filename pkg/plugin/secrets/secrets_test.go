package secrets

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestJSONField(t *testing.T) {
	got, err := JSONField([]byte(`{"user":"u","password":"p1"}`), "password")
	require.NoError(t, err)
	require.Equal(t, "p1", got)

	_, err = JSONField([]byte(`{"user":"u"}`), "password")
	require.ErrorIs(t, err, ErrNotFound)

	const value = "s3cr3t-not-json"
	_, err = JSONField([]byte(value), "k")
	require.ErrorContains(t, err, "needs a JSON object")
	require.NotContains(t, err.Error(), value, "a secret that is not JSON is not quoted")

	_, err = JSONField([]byte(`{"n":1}`), "n")
	require.ErrorContains(t, err, "not a string")
}
