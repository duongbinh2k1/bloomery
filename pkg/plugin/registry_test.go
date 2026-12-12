package plugin

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

type thing struct{ name string }

func TestRegistry(t *testing.T) {
	r := NewRegistry[*thing]("thing")
	r.Register("b", func(context.Context, Config, Host) (*thing, error) { return &thing{"b"}, nil })
	r.Register("a", func(_ context.Context, cfg Config, _ Host) (*thing, error) {
		var c struct {
			Fail bool `json:"fail"`
		}
		if err := cfg.Decode(&c); err != nil {
			return nil, err
		}
		if c.Fail {
			return nil, errors.New("boom")
		}
		return &thing{"a"}, nil
	})
	require.Equal(t, []string{"a", "b"}, r.Names())

	got, err := r.New(t.Context(), "a", nil, Host{})
	require.NoError(t, err)
	require.Equal(t, "a", got.name)
	_, err = r.New(t.Context(), "a", Config{"fail": true}, Host{})
	require.ErrorContains(t, err, `thing plugin "a": boom`)
	_, err = r.New(t.Context(), "a", Config{"typo": 1}, Host{})
	require.ErrorContains(t, err, "unknown field")
	_, err = r.New(t.Context(), "zzz", nil, Host{})
	require.ErrorContains(t, err, `unknown thing plugin "zzz" (have [a b])`)

	require.Panics(t, func() { r.Register("a", func(context.Context, Config, Host) (*thing, error) { return nil, nil }) })
	require.Panics(t, func() { r.Register("", func(context.Context, Config, Host) (*thing, error) { return nil, nil }) })
	require.Panics(t, func() { r.Register("c", nil) })
}

type fakeSecrets map[string]string

func (f fakeSecrets) Secret(_ context.Context, name string) (string, error) {
	if v, ok := f[name]; ok {
		return v, nil
	}
	return "", ErrSecretNotSet
}

func TestHostSecrets(t *testing.T) {
	t.Setenv("PLUGIN_TEST_SECRET", "from-env")
	v, err := Host{}.Secret(t.Context(), "PLUGIN_TEST_SECRET")
	require.NoError(t, err)
	require.Equal(t, "from-env", v, "the zero host reads the environment")
	_, err = Host{}.Secret(t.Context(), "PLUGIN_TEST_UNSET")
	require.ErrorIs(t, err, ErrSecretNotSet)

	secrets := fakeSecrets{"PLUGIN_TEST_SECRET": "from-store"}
	h := Host{Secrets: secrets}
	sv := h.Var("PLUGIN_TEST_SECRET")
	require.NoError(t, sv.Check(t.Context()))
	secrets["PLUGIN_TEST_SECRET"] = "rotated"
	got, err := sv.Get(t.Context())
	require.NoError(t, err)
	require.Equal(t, "rotated", got, "a var reads the current value each time")
	require.ErrorIs(t, h.Var("NOPE").Check(t.Context()), ErrSecretNotSet)
}
