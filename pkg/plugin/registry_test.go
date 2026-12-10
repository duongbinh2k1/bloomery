package plugin

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

type thing struct{ name string }

func TestRegistry(t *testing.T) {
	r := NewRegistry[*thing]("thing")
	r.Register("b", func(Config) (*thing, error) { return &thing{"b"}, nil })
	r.Register("a", func(cfg Config) (*thing, error) {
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

	got, err := r.New("a", nil)
	require.NoError(t, err)
	require.Equal(t, "a", got.name)
	_, err = r.New("a", Config{"fail": true})
	require.ErrorContains(t, err, `thing plugin "a": boom`)
	_, err = r.New("a", Config{"typo": 1})
	require.ErrorContains(t, err, "unknown field")
	_, err = r.New("zzz", nil)
	require.ErrorContains(t, err, `unknown thing plugin "zzz" (have [a b])`)

	require.Panics(t, func() { r.Register("a", func(Config) (*thing, error) { return nil, nil }) })
	require.Panics(t, func() { r.Register("", func(Config) (*thing, error) { return nil, nil }) })
	require.Panics(t, func() { r.Register("c", nil) })
}
